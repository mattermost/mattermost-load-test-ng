// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// Possible actions for the IDP authentication
type authIDPAction string

const (
	authIDPLogin  authIDPAction = "login"
	authIDPSignup authIDPAction = "signup"
)

var (
	keycloakIDPLoginFormActionRegex = regexp.MustCompile(`action=["'](.*?)["']`)
	keycloakSAMLInputValueRegex     = regexp.MustCompile(`input type=["']hidden["'] name=["'](\w+)["'] value=["'](.*?)["']`)
)

// SignUp signs up the user with the given credentials.
func (ue *UserEntity) SignUp(email, username, password string) error {
	var newUser *model.User
	var err error

	switch ue.config.AuthenticationType {
	case AuthenticationTypeSAML:
		fallthrough
	case AuthenticationTypeOpenID:
		if err := ue.authIDP(authIDPSignup, ue.config.AuthenticationType); err != nil {
			return fmt.Errorf("error while signing up using %s: %w", ue.config.AuthenticationType, err)
		}

		newUser, _, err = ue.client.GetUserByEmail(context.Background(), email, "")
		if err != nil {
			return fmt.Errorf("error while getting user by email: %w", err)
		}

	default:
		user := model.User{
			Email:    email,
			Username: username,
			Password: password,
		}

		newUser, _, err = ue.client.CreateUser(context.Background(), &user)
		if err != nil {
			return err
		}

		newUser.Password = password
	}
	return ue.store.SetUser(newUser)
}

// authIDP logs the user in using the specified idp
func (ue *UserEntity) authIDP(action authIDPAction, provider string) error {
	if action != authIDPLogin && action != authIDPSignup {
		return errors.New("invalid idp auth action")
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return fmt.Errorf("error while creating cookie jar: %w", err)
	}

	client := &http.Client{
		Jar: jar,
	}

	// make a request to the provider login page of mattermost
	var authURL string
	switch provider {
	case AuthenticationTypeSAML:
		authURL = ue.client.URL + "/login/sso/saml"
	case AuthenticationTypeOpenID:
		authURL = ue.client.URL + "/oauth/openid/" + string(action)
	default:
		return fmt.Errorf("invalid idp provider: %s", provider)
	}

	resp, err := client.Get(authURL)
	if err != nil {
		return fmt.Errorf("error while making request to %s %s page: %w", provider, action, err)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("error while reading response body: %w", err)
	}
	resp.Body.Close()

	loginURLMatches := keycloakIDPLoginFormActionRegex.FindSubmatch(body)
	if len(loginURLMatches) == 0 {
		return errors.New("login URL not found in keyloak login page, there was probably an error or the configuration is wrong")
	}
	loginURL := string(loginURLMatches[1])

	loginResponse, err := client.PostForm(loginURL, url.Values{
		"username": {ue.config.Username},
		"password": {ue.config.Password},
	})
	if err != nil {
		return fmt.Errorf("error while %s in: %w", action, err)
	}

	if loginResponse.StatusCode != http.StatusOK {
		return fmt.Errorf("%s failed with status code %d", action, loginResponse.StatusCode)
	}

	// Perform an extra step when doing SAML authentication, since the Keycloak server won't redirect
	// to the Mattermost server automatically, instead it will display a form with the SAML response
	// that needs to be submitted to the Mattermost server. This is done via Javascript in the browser,
	// but we can simulate it by parsing the form and doing the same request manually.
	if provider == AuthenticationTypeSAML {
		samlResponseBody, err := io.ReadAll(loginResponse.Body)
		if err != nil {
			return fmt.Errorf("error while reading saml response body: %w", err)
		}
		loginResponse.Body.Close()

		redirectURLMatcher := keycloakIDPLoginFormActionRegex.FindSubmatch(samlResponseBody)
		if len(redirectURLMatcher) == 0 {
			return errors.New("redirect URL not found in SAML login page, there was probably an error in configuration or the login page changed and the regular expression requires updating")
		}
		formURL := string(redirectURLMatcher[1])

		inputMatcher := keycloakSAMLInputValueRegex.FindAllSubmatch(samlResponseBody, -1)
		if len(inputMatcher) == 0 {
			return errors.New("input values not found in SAML login page, there was probably an error or the configuration is wrong")
		}
		queryParams := url.Values{}
		for _, matches := range inputMatcher {
			if len(matches) != 3 {
				return errors.New("invalid input value found in SAML login page, there was probably an error or the configuration is wrong")
			}
			queryParams.Add(string(matches[1]), string(matches[2]))
		}

		samlForm, err := client.PostForm(formURL, queryParams)
		if err != nil {
			return fmt.Errorf("error while posting SAML form: %w", err)
		}
		samlForm.Body.Close()
		if samlForm.StatusCode != http.StatusOK {
			return fmt.Errorf("SAML form failed with status code %d", samlForm.StatusCode)
		}
	}

	serverURL, err := url.Parse(ue.client.URL)
	if err != nil {
		return fmt.Errorf("error while parsing server URL: %w", err)
	}
	cookies := jar.Cookies(serverURL)
	for _, cookie := range cookies {
		if cookie.Name == "MMAUTHTOKEN" {
			ue.client.SetToken(cookie.Value)
			return nil
		}
	}

	return fmt.Errorf("Token was not found in headers")
}

// Login logs the user in. It authenticates a user and starts a new session.
func (ue *UserEntity) Login() error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	var loggedUser *model.User

	switch ue.config.AuthenticationType {
	case AuthenticationTypeSAML:
		fallthrough
	case AuthenticationTypeOpenID:
		if err := ue.authIDP(authIDPLogin, ue.config.AuthenticationType); err != nil {
			return fmt.Errorf("error while logging in using %s: %w", ue.config.AuthenticationType, err)
		}

		loggedUser, _, err = ue.client.GetUserByEmail(context.Background(), user.Email, "")
		if err != nil {
			return fmt.Errorf("error while getting user by email through %s: %w", ue.config.AuthenticationType, err)
		}
	default:
		loggedUser, _, err = ue.client.Login(context.Background(), user.Email, user.Password)
		if err != nil {
			return fmt.Errorf("error while logging in: %w", err)
		}
	}

	// We need to set user again because the user ID does not get set
	// if a user is already signed up.
	if err := ue.store.SetUser(loggedUser); err != nil {
		return fmt.Errorf("error while setting user: %w", err)
	}
	return nil
}

// Logout logs the user out. It terminates the current user's session.
func (ue *UserEntity) Logout() error {
	_, err := ue.client.Logout(context.Background())
	if err != nil {
		return err
	}

	return nil
}

// GetClientConfig fetches and stores the limited server's configuration for logged in user.
func (ue *UserEntity) GetClientConfig() error {
	config, _, err := ue.client.GetClientConfig(context.Background(), "")
	if err != nil {
		return err
	}
	ue.store.SetClientConfig(config)
	return nil
}

// GetConfig fetches and stores the server's configuration.
func (ue *UserEntity) GetConfig() error {
	config, _, err := ue.client.GetConfig(context.Background())
	if err != nil {
		return err
	}
	ue.store.SetConfig(config)
	return nil
}

// GetMe loads user's information into the store and returns its id.
func (ue *UserEntity) GetMe() (string, error) {
	user, _, err := ue.client.GetMe(context.Background(), "")
	if err != nil {
		return "", err
	}

	ue.store.ReceivedMe(user)

	return user.Id, nil
}

// GetPreferences fetches and store the user's preferences.
func (ue *UserEntity) GetPreferences() error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}

	preferences, _, err := ue.client.GetPreferences(context.Background(), user.Id)
	if err != nil {
		return err
	}

	ue.store.ReceivedPreferences(preferences)
	return nil
}

// UpdatePreferences updates the user's preferences.
func (ue *UserEntity) UpdatePreferences(pref model.Preferences) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}

	if pref == nil {
		return errors.New("userentity: pref should not be nil")
	}

	_, err = ue.client.UpdatePreferences(context.Background(), user.Id, pref)
	if err != nil {
		return err
	}

	ue.store.ReceivedPreferences(pref)
	return nil
}

// CreateUser creates a new user with the given information.
func (ue *UserEntity) CreateUser(user *model.User) (string, error) {
	user, _, err := ue.client.CreateUser(context.Background(), user)
	if err != nil {
		return "", err
	}

	return user.Id, nil
}

// UpdateUser updates the given user with the given information.
func (ue *UserEntity) UpdateUser(user *model.User) error {
	user, _, err := ue.client.UpdateUser(context.Background(), user)
	if err != nil {
		return err
	}

	ue.receiveUser(user)
	return nil
}

// UpdateUserRoles updates the given userId with the given role ids.
func (ue *UserEntity) UpdateUserRoles(userId, roles string) error {
	_, err := ue.client.UpdateUserRoles(context.Background(), userId, roles)
	if err != nil {
		return err
	}

	return nil
}

// PatchUser patches a given user with the given information.
func (ue *UserEntity) PatchUser(userId string, patch *model.UserPatch) error {
	user, _, err := ue.client.PatchUser(context.Background(), userId, patch)

	if err != nil {
		return err
	}

	ue.receiveUser(user)
	return nil
}

// receiveUser stores the given user as the current user if it is, or as a
// profile otherwise.
func (ue *UserEntity) receiveUser(user *model.User) {
	if user.Id == ue.store.Id() {
		ue.store.ReceivedMe(user)
		return
	}
	ue.store.ReceivedProfile(user)
}

// GetUsersByIds fetches and stores the specified users.
// It returns a list of those users' ids.
func (ue *UserEntity) GetUsersByIds(userIds []string, since int64) ([]string, error) {
	opts := &model.UserGetByIdsOptions{
		Since: since,
	}
	users, _, err := ue.client.GetUsersByIdsWithOptions(context.Background(), userIds, opts)
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedProfilesList(users)

	newUserIds := make([]string, len(users))
	for i, user := range users {
		newUserIds[i] = user.Id
	}
	return newUserIds, nil
}

// GetUsersByUsername fetches and stores users for the given usernames.
// It returns a list of those users' ids.
func (ue *UserEntity) GetUsersByUsernames(usernames []string) ([]string, error) {
	users, _, err := ue.client.GetUsersByUsernames(context.Background(), usernames)
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedProfilesList(users)

	newUserIds := make([]string, len(users))
	for i, user := range users {
		newUserIds[i] = user.Id
	}
	return newUserIds, nil
}

// GetUserStatus fetches and stores the status for the user.
func (ue *UserEntity) GetUserStatus() error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}

	status, _, err := ue.client.GetUserStatus(context.Background(), user.Id, "")
	if err != nil {
		return err
	}

	ue.receiveStatuses([]*model.Status{status})
	return nil
}

// receiveStatuses stores the statuses, with their DND end time, manual flag
// and last activity, in a single call per reducer.
func (ue *UserEntity) receiveStatuses(statusList []*model.Status) {
	statuses := make(map[string]string, len(statusList))
	dndEndTimes := make(map[string]int64, len(statusList))
	manual := make(map[string]bool, len(statusList))
	lastActivities := make(map[string]int64, len(statusList))
	for _, status := range statusList {
		if status == nil {
			continue
		}
		statuses[status.UserId] = status.Status
		dndEndTimes[status.UserId] = status.DNDEndTime
		manual[status.UserId] = status.Manual
		lastActivities[status.UserId] = status.LastActivityAt
	}
	ue.store.BatchActions(
		store.Action{Type: store.UsersReceivedStatuses, Data: statuses},
		store.Action{Type: store.UsersReceivedDndEndTimes, Data: dndEndTimes},
		store.Action{Type: store.UsersReceivedStatusesIsManual, Data: manual},
		store.Action{Type: store.UsersReceivedLastActivities, Data: lastActivities},
	)
}

// GetUsersStatusesByIds fetches and stores statuses for the specified users.
func (ue *UserEntity) GetUsersStatusesByIds(userIds []string) error {
	statusList, _, err := ue.client.GetUsersStatusesByIds(context.Background(), userIds)
	if err != nil {
		return err
	}

	ue.receiveStatuses(statusList)
	return nil
}

// GetUsersInChannel fetches and stores users in the specified channel. Returns
// a list of ids of the users.
func (ue *UserEntity) GetUsersInChannel(channelId string, page, perPage int) ([]string, error) {
	if len(channelId) == 0 {
		return nil, errors.New("userentity: channelId should not be empty")
	}

	users, _, err := ue.client.GetUsersInChannel(context.Background(), channelId, page, perPage, "")
	if err != nil {
		return nil, err
	}

	userIds := make([]string, len(users))
	for i := range users {
		userIds[i] = users[i].Id
	}

	ue.store.ReceivedProfilesList(users)
	return userIds, nil
}

// GetUsers fetches and stores all users. It returns a list of those users' ids.
// If perPage is more than the maxPageSize at the server, it will paginate
// through the list. In that case, it might fetch more than users asked since
// it will always get maxPageSize sized chunks.
func (ue *UserEntity) GetUsers(page, perPage int) ([]string, error) {
	userIds := make([]string, 0, perPage)

	// 200 is the hardcoded limit of the server.
	// It's exposed via the web package, but it's outside the contract
	// of the public module, so we hardcode here for simplicity.
	const maxPageSize = 200
	var remaining int
	if perPage > maxPageSize {
		remaining = perPage
		perPage = maxPageSize
	}

	for {
		users, _, err := ue.client.GetUsers(context.Background(), page, perPage, "")
		if err != nil {
			return nil, err
		}
		ue.store.ReceivedProfilesList(users)
		for i := range users {
			userIds = append(userIds, users[i].Id)
		}

		if len(users) < remaining {
			page++
			remaining -= perPage
			continue
		}
		break
	}

	return userIds, nil
}

// GetUsersNotInChannel returns a list of user ids not in a given channel.
func (ue *UserEntity) GetUsersNotInChannel(teamId, channelId string, page, perPage int) ([]string, error) {
	users, _, err := ue.client.GetUsersNotInChannel(context.Background(), teamId, channelId, page, perPage, "")
	if err != nil {
		return nil, err
	}

	userIds := make([]string, len(users))
	for i := range users {
		userIds[i] = users[i].Id
	}

	ue.store.ReceivedProfilesList(users)
	return userIds, nil
}

// SetProfileImage sets the profile image for the user.
func (ue *UserEntity) SetProfileImage(data []byte) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	_, err = ue.client.SetProfileImage(context.Background(), user.Id, data)
	if err != nil {
		return err
	}
	return nil
}

// GetProfileImageForUser fetches and stores the profile image for the user.
func (ue *UserEntity) GetProfileImageForUser(userId string, lastPictureUpdate int) error {
	_, resp, err := ue.client.GetProfileImage(context.Background(), userId, strconv.Itoa(lastPictureUpdate))
	if err != nil {
		return err
	}

	if resp.Etag == "" {
		lastPictureUpdate = 0
	} else {
		lastPictureUpdate, err = strconv.Atoi(resp.Etag)
		if err != nil {
			return fmt.Errorf("failed to parse response ETag as an integer: %q", resp.Etag)
		}
	}

	return ue.store.SetProfileImage(userId, lastPictureUpdate)
}

// SearchUsers performs a user search. It returns a list of users that matched.
func (ue *UserEntity) SearchUsers(search *model.UserSearch) ([]*model.User, error) {
	users, _, err := ue.client.SearchUsers(context.Background(), search)
	if err != nil {
		return nil, err
	}
	return users, nil
}

// AutocompleteUsersInChannel performs autocomplete of a username in a specified team and channel.
// It returns the users in the system based on the given username.
func (ue *UserEntity) AutocompleteUsersInChannel(teamId, channelId, username string, limit int) (map[string]bool, error) {
	users, _, err := ue.client.AutocompleteUsersInChannel(context.Background(), teamId, channelId, username, limit, "")
	if err != nil {
		return nil, err
	}
	if users == nil {
		return nil, errors.New("nil users")
	}
	usersMap := make(map[string]bool, len(users.Users)+len(users.OutOfChannel))
	for _, u := range users.Users {
		usersMap[u.Id] = true
	}
	for _, u := range users.OutOfChannel {
		usersMap[u.Id] = false
	}

	return usersMap, nil
}

// AutoCompleteUsersInTeam performs autocomplete of a username
// in a specified team.
// It returns the users in the system based on the given username.
func (ue *UserEntity) AutocompleteUsersInTeam(teamId, username string, limit int) (map[string]bool, error) {
	users, _, err := ue.client.AutocompleteUsersInTeam(context.Background(), teamId, username, limit, "")
	if err != nil {
		return nil, err
	}
	if users == nil {
		return nil, errors.New("nil users")
	}
	usersMap := make(map[string]bool, len(users.Users)+len(users.OutOfChannel))
	for _, u := range users.Users {
		usersMap[u.Id] = true
	}
	for _, u := range users.OutOfChannel {
		usersMap[u.Id] = false
	}

	return usersMap, nil
}

// GetRolesByName fetches and stores roles for the given names.
// It returns a list of role ids.
func (ue *UserEntity) GetRolesByNames(roleNames []string) ([]string, error) {
	roles, _, err := ue.client.GetRolesByNames(context.Background(), roleNames)
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedRoles(roles)

	roleIds := make([]string, len(roles))
	for i, role := range roles {
		roleIds[i] = role.Id
	}
	return roleIds, nil
}

func (ue *UserEntity) UpdateCustomStatus(userID string, status *model.CustomStatus) error {
	_, _, err := ue.client.UpdateUserCustomStatus(context.Background(), userID, status)
	if err != nil {
		return err
	}
	return nil
}

func (ue *UserEntity) RemoveCustomStatus(userID string) error {
	_, err := ue.client.RemoveUserCustomStatus(context.Background(), userID)
	if err != nil {
		return err
	}
	return nil
}

func (ue *UserEntity) GetUsersForReporting(options *model.UserReportOptions) ([]*model.UserReport, error) {
	report, _, err := ue.client.GetUsersForReporting(context.Background(), options)
	if err != nil {
		return nil, err
	}

	return report, nil
}

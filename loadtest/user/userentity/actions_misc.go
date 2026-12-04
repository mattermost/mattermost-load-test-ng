// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/graph-gophers/graphql-go"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user"
	"github.com/mattermost/mattermost/server/public/model"
)

// GetEmojiList fetches and stores a list of custom emoji.
func (ue *UserEntity) GetEmojiList(page, perPage int) error {
	emojis, _, err := ue.client.GetEmojiList(context.Background(), page, perPage)
	if err != nil {
		return err
	}
	return ue.store.SetEmojis(emojis)
}

// GetEmojiImage fetches the image for a given emoji.
func (ue *UserEntity) GetEmojiImage(emojiId string) error {
	_, _, err := ue.client.GetEmojiImage(context.Background(), emojiId)
	if err != nil {
		return err
	}

	return nil
}

// UploadEmoji uploads the given emoji to the server.
func (ue *UserEntity) UploadEmoji(emoji *model.Emoji, image []byte, filename string) error {
	_, _, err := ue.client.CreateEmoji(context.Background(), emoji, image, filename)
	if err != nil {
		return err
	}

	return nil
}

// GetWebappPlugins fetches webapp plugins.
func (ue *UserEntity) GetWebappPlugins() error {
	_, _, err := ue.client.GetWebappPlugins(context.Background())
	if err != nil {
		return err
	}

	return nil
}

// GetClientLicense fetched and stores the client license.
// It returns the client license in the old format.
func (ue *UserEntity) GetClientLicense() error {
	license, _, err := ue.client.GetOldClientLicense(context.Background(), "")
	if err != nil {
		return err
	}
	if err := ue.store.SetLicense(license); err != nil {
		return err
	}
	return nil
}

// ClearUserData calls the Clear method on the underlying UserStore.
func (ue *UserEntity) ClearUserData() {
	ue.store.Clear()
}

// GetLogs fetches the server logs.
func (ue *UserEntity) GetLogs(page, perPage int) error {
	_, _, err := ue.client.GetLogs(context.Background(), page, perPage)
	if err != nil {
		return err
	}
	return nil
}

// GetAnalytics fetches the system analytics.
func (ue *UserEntity) GetAnalytics() error {
	_, _, err := ue.client.GetAnalyticsOld(context.Background(), "", "")
	if err != nil {
		return err
	}
	return nil
}

// GetClusterStatus fetches the cluster status.
func (ue *UserEntity) GetClusterStatus() error {
	_, _, err := ue.client.GetClusterStatus(context.Background())
	if err != nil {
		return err
	}

	return nil
}

// GetPluginStatuses fetches the plugin statuses.
func (ue *UserEntity) GetPluginStatuses() error {
	// Need to do it manually until MM-25405 is resolved.
	_, _, err := ue.client.GetPluginStatuses(context.Background())
	if err != nil {
		return err
	}

	return nil
}

// UpdateConfig updates the config with cfg.
func (ue *UserEntity) UpdateConfig(cfg *model.Config) error {
	cfg, _, err := ue.client.UpdateConfig(context.Background(), cfg)
	if err != nil {
		return err
	}
	ue.store.SetConfig(cfg)
	return nil
}

// MessageExport creates a job for a compliance message export
func (ue *UserEntity) MessageExport() error {
	messageExportJob := &model.Job{
		Type: "message_export",
	}

	_, _, err := ue.client.CreateJob(context.Background(), messageExportJob)
	if err != nil {
		return err
	}
	return nil
}

// GetInitialDataGQL is a method to get the initial use data via GraphQL.
func (ue *UserEntity) GetInitialDataGQL() error {
	var q struct {
		Config      map[string]string `json:"config"`
		User        gqlUser           `json:"user"`
		TeamMembers []gqlTeamMember   `json:"teamMembers"`
	}

	input := &user.GraphQLInput{
		OperationName: "gqlWebCurrentUserInfo",
		Query: `
			query gqlWebCurrentUserInfo($id: String = "me") {
				config
				user(id: $id) {
					id
					username
					email
					firstName
					lastName
					createAt
					updateAt
					deleteAt
					emailVerified
					isBot
					isGuest
					isSystemAdmin
					timezone
					props
					notifyProps
					roles {
						id
						name
						permissions
					}
					preferences {
						name
						user_id: userId
						category
						value
					}
				}
				teamMembers(userId: $id) {
					team {
						id
						display_name: displayName
						name
						create_at: createAt
						update_at: updateAt
						delete_at: deleteAt
						description
						email
						type
						company_name: companyName
						allowed_domains: allowedDomains
						invite_id: inviteId
						last_team_icon_update: lastTeamIconUpdate
						group_constrained: groupConstrained
						allow_open_invite: allowOpenInvite
						scheme_id: schemeId
						policy_id: policyId
					}
					delete_at: deleteAt
					scheme_guest: schemeGuest
					scheme_user: schemeUser
					scheme_admin: schemeAdmin
				}
			}
	`}

	gqlResp, err := ue.getGqlResponse(input)
	if err != nil {
		return err
	}

	err = json.Unmarshal(gqlResp.Data, &q)
	if err != nil {
		return err
	}

	// And writing them all back to the store.
	user, prefs, roles := convertToTypedUser(q.User)
	teams, tms := convertToTypedTeams(user.Id, q.TeamMembers)
	ue.store.SetPreferences(prefs)
	ue.store.SetUser(user)
	ue.store.SetRoles(roles)
	ue.store.SetClientConfig(q.Config)
	ue.store.SetTeams(teams)
	for _, tm := range tms {
		ue.store.SetTeamMember(tm.TeamId, tm)
	}
	return nil
}

func (ue *UserEntity) prepareRequest(method, url string, data io.Reader, headers map[string]string) (*http.Request, error) {
	rq, err := http.NewRequest(method, url, data)
	if err != nil {
		return nil, err
	}

	for k, v := range headers {
		rq.Header.Set(k, v)
	}

	rq.Header.Set(model.HeaderAuth, ue.client.AuthType+" "+ue.client.AuthToken)

	return rq, nil
}

func (ue *UserEntity) getGqlResponse(input any) (*graphql.Response, error) {
	buf, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}

	req, err := ue.prepareRequest(http.MethodPost,
		getGQLURL(ue.client.URL),
		bytes.NewReader(buf),
		map[string]string{})
	if err != nil {
		return nil, err
	}

	resp, err := ue.client.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp)

	var gqlResp *graphql.Response
	err = json.NewDecoder(resp.Body).Decode(&gqlResp)
	if err != nil {
		return nil, err
	}

	if len(gqlResp.Errors) > 0 {
		tmp := ""
		for _, err := range gqlResp.Errors {
			tmp += err.Error() + " "
		}
		return nil, errors.New(tmp)
	}

	return gqlResp, nil
}

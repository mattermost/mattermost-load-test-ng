// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// Mirrors W/reducers/entities/users.ts and W/selectors/entities/users.ts.

// usersState holds the users slice: profiles, statuses and the data coupled to
// a user (profile image, custom profile attribute values).
type usersState struct {
	profiles      *ringMap[string, model.User]
	statuses      *ringMap[string, model.Status]
	profileImages map[string]int
	cpaFields     []*model.PropertyField
	cpaValues     map[string]map[string]json.RawMessage
}

func newUsersState(config *Config) (usersState, error) {
	profiles, err := newRingMap[string, model.User](config.MaxStoredUsers)
	if err != nil {
		return usersState{}, err
	}
	statuses, err := newRingMap[string, model.Status](config.MaxStoredStatuses)
	if err != nil {
		return usersState{}, err
	}
	return usersState{profiles: profiles, statuses: statuses}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The containers are kept.
func (u *usersState) reset() {
	u.profiles.reset()
	u.statuses.reset()
	u.profileImages = map[string]int{}
	u.cpaValues = map[string]map[string]json.RawMessage{}
}

// currentUserIdLocked returns the id of the current user.
// The caller holds s.lock.
func (s *MemStore) currentUserIdLocked() string {
	if s.user == nil {
		return ""
	}
	return s.user.Id
}

// Id returns the id for the stored user.
func (s *MemStore) Id() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.user == nil {
		return ""
	}
	return s.user.Id
}

// Username returns the username for the stored user.
func (s *MemStore) Username() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.user == nil {
		return ""
	}
	return s.user.Username
}

// Email returns the email for the stored user.
func (s *MemStore) Email() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.user == nil {
		return ""
	}
	return s.user.Email
}

// Password returns the password for the stored user.
func (s *MemStore) Password() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.user == nil {
		return ""
	}
	return s.user.Password
}

// User returns the stored user.
func (s *MemStore) User() (*model.User, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.user, nil
}

// SetUser stores the given user.
func (s *MemStore) SetUser(user *model.User) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if user == nil {
		return errors.New("memstore: user should not be nil")
	}
	restorePrivateData(s.user, user)
	s.user = user
	return nil
}

// GetUser returns the user for the given userId.
func (s *MemStore) GetUser(userId string) (model.User, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var user model.User

	if len(userId) == 0 {
		return user, errors.New("memstore: userId should not be empty")
	}

	if u, ok := s.userByIdLocked(userId); ok {
		user = u
	}

	return user, nil
}

// Users returns all users in the store.
func (s *MemStore) Users() ([]model.User, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	users := make([]model.User, 0, s.users.profiles.len())
	s.users.profiles.each(func(_ string, u *model.User) bool {
		users = append(users, *u)
		return true
	})

	return users, nil
}

// SetUsers stores the given users.
func (s *MemStore) SetUsers(users []*model.User) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	for _, user := range users {
		s.upsertProfileLocked(user)
	}
	return nil
}

// Status returns the status for the given userId.
func (s *MemStore) Status(userId string) (model.Status, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var status model.Status

	if len(userId) == 0 {
		return status, errors.New("memstore: userId should not be empty")
	}

	if st, ok := s.users.statuses.get(userId); ok {
		status = *st
	}
	return status, nil
}

// SetStatus stores the status for the given userId.
func (s *MemStore) SetStatus(userId string, status *model.Status) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if len(userId) == 0 {
		return errors.New("memstore: userId should not be empty")
	}

	if status == nil {
		return errors.New("memstore: status should not be nil")
	}

	if userId != status.UserId {
		return errors.New("memstore: status is not valid")
	}

	s.users.statuses.upsert(userId, status)

	return nil
}

// ProfileImageLastUpdated returns the etag returned by the server when first
// fetched, which is the last time the picture was updated, or zero if the
// image is not stored.
func (s *MemStore) ProfileImageLastUpdated(userId string) (int, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if userId == "" {
		return 0, errors.New("memstore: userId should not be empty")
	}

	return s.users.profileImages[userId], nil
}

// SetProfileImage sets as stored the profile image for the given user.
func (s *MemStore) SetProfileImage(userId string, lastPictureUpdate int) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if userId == "" {
		return errors.New("memstore: userId should not be empty")
	}

	// Only for stored users, so the map does not outlive them.
	if _, ok := s.userByIdLocked(userId); !ok {
		return nil
	}
	s.users.profileImages[userId] = lastPictureUpdate
	return nil
}

func (s *MemStore) SetCPAFields(fields []*model.PropertyField) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.users.cpaFields = fields
	return nil
}

func (s *MemStore) GetCPAFields() []*model.PropertyField {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return slices.Clone(s.users.cpaFields)
}

func (s *MemStore) SetCPAValues(userID string, values map[string]json.RawMessage) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if _, ok := s.userByIdLocked(userID); !ok {
		return nil
	}
	s.users.cpaValues[userID] = values
	return nil
}

func (s *MemStore) GetCPAValues(userID string) map[string]json.RawMessage {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return maps.Clone(s.users.cpaValues[userID])
}

// userByIdLocked returns a copy of the stored user. The current user is pinned:
// it is found even if its profile was evicted from the ring.
// The caller holds s.lock.
func (s *MemStore) userByIdLocked(userId string) (model.User, bool) {
	if u, ok := s.users.profiles.get(userId); ok {
		return *u, true
	}
	if s.user != nil && s.user.Id == userId {
		return *s.user, true
	}
	return model.User{}, false
}

// dropUserDataLocked removes the data coupled to a user that is no longer
// stored. The current user keeps its data.
// The caller holds s.lock.
func (s *MemStore) dropUserDataLocked(userId string) {
	if userId == s.currentUserIdLocked() {
		return
	}
	delete(s.users.cpaValues, userId)
	delete(s.users.profileImages, userId)
}

// upsertProfileLocked stores a copy of the user in the ring, dropping the data
// coupled to the user evicted to make room.
// The caller holds s.lock.
func (s *MemStore) upsertProfileLocked(u *model.User) {
	if evictedKey, _, didEvict := s.users.profiles.upsert(u.Id, u); didEvict {
		s.dropUserDataLocked(evictedKey)
	}
}

// mergeProfile returns the result of merging a received profile over the stored
// one, like receiveUserProfile does. Sanitized profiles (without notify props)
// do not overwrite the private data of a stored one.
func mergeProfile(existing, received *model.User) model.User {
	merged := *received
	restorePrivateData(existing, &merged)
	if len(existing.NotifyProps) > 0 && len(received.NotifyProps) == 0 {
		merged.Email = existing.Email
		merged.FirstName = existing.FirstName
		merged.LastName = existing.LastName
		merged.LastPasswordUpdate = existing.LastPasswordUpdate
		merged.AuthService = existing.AuthService
		merged.NotifyProps = existing.NotifyProps
	}
	return merged
}

// receiveProfileLocked merges the profile into the ring. It is a no-op if the
// result equals the stored profile.
// The caller holds s.lock.
func (s *MemStore) receiveProfileLocked(u *model.User) {
	if u == nil || u.Id == "" {
		return
	}
	existing, ok := s.users.profiles.get(u.Id)
	if !ok {
		s.upsertProfileLocked(u)
		return
	}
	merged := mergeProfile(existing, u)
	if reflect.DeepEqual(*existing, merged) {
		return
	}
	s.upsertProfileLocked(&merged)
}

// receivedMeLocked handles RECEIVED_ME. The current user lives in s.user, which
// pins it; a profile of it stored in the ring is kept up to date.
// The caller holds s.lock.
func (s *MemStore) receivedMeLocked(u *model.User) {
	if u == nil {
		return
	}
	me := *u
	restorePrivateData(s.user, &me)
	s.user = &me
	if _, ok := s.users.profiles.get(me.Id); ok {
		s.upsertProfileLocked(&me)
	}
}

// statusSlotLocked returns the stored status of the user, creating an empty one
// if there is none.
// The caller holds s.lock.
func (s *MemStore) statusSlotLocked(userId string) *model.Status {
	if st, ok := s.users.statuses.get(userId); ok {
		return st
	}
	s.users.statuses.upsert(userId, &model.Status{UserId: userId})
	st, _ := s.users.statuses.get(userId)
	return st
}

func (s *MemStore) receivedStatusesLocked(statuses map[string]string) {
	for id, status := range statuses {
		s.statusSlotLocked(id).Status = status
	}
}

func (s *MemStore) receivedDndEndTimesLocked(times map[string]int64) {
	for id, t := range times {
		s.statusSlotLocked(id).DNDEndTime = t
	}
}

func (s *MemStore) receivedStatusesIsManualLocked(manual map[string]bool) {
	for id, m := range manual {
		s.statusSlotLocked(id).Manual = m
	}
}

func (s *MemStore) receivedLastActivitiesLocked(activities map[string]int64) {
	for id, t := range activities {
		s.statusSlotLocked(id).LastActivityAt = t
	}
}

func (s *MemStore) profileNoLongerVisibleLocked(userId string) {
	s.users.profiles.remove(userId)
	s.users.statuses.remove(userId)
	s.dropUserDataLocked(userId)
}

// receivedCPAValuesLocked merges the values into those of a stored user.
// The caller holds s.lock.
func (s *MemStore) receivedCPAValuesLocked(userId string, values map[string]json.RawMessage) {
	if _, ok := s.userByIdLocked(userId); !ok {
		return
	}
	existing := s.users.cpaValues[userId]
	if existing == nil {
		existing = make(map[string]json.RawMessage, len(values))
		s.users.cpaValues[userId] = existing
	}
	maps.Copy(existing, values)
}

func (s *MemStore) clearCPAValuesLocked(fieldId string) {
	for _, values := range s.users.cpaValues {
		delete(values, fieldId)
	}
}

// ReceivedMe handles RECEIVED_ME.
func (s *MemStore) ReceivedMe(u *model.User) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedMeLocked(u)
}

// ReceivedProfile handles RECEIVED_PROFILE.
func (s *MemStore) ReceivedProfile(u *model.User) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receiveProfileLocked(u)
}

// ReceivedProfilesList handles RECEIVED_PROFILES_LIST.
func (s *MemStore) ReceivedProfilesList(users []*model.User) {
	s.lock.Lock()
	defer s.lock.Unlock()
	for _, u := range users {
		s.receiveProfileLocked(u)
	}
}

// ReceivedStatuses handles RECEIVED_STATUSES: status by user id.
func (s *MemStore) ReceivedStatuses(statuses map[string]string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedStatusesLocked(statuses)
}

// ReceivedDndEndTimes handles RECEIVED_DND_END_TIMES: end time by user id.
func (s *MemStore) ReceivedDndEndTimes(times map[string]int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedDndEndTimesLocked(times)
}

// ReceivedStatusesIsManual handles RECEIVED_STATUSES_IS_MANUAL.
func (s *MemStore) ReceivedStatusesIsManual(manual map[string]bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedStatusesIsManualLocked(manual)
}

// ReceivedLastActivities handles RECEIVED_LAST_ACTIVITIES.
func (s *MemStore) ReceivedLastActivities(activities map[string]int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedLastActivitiesLocked(activities)
}

// ProfileNoLongerVisible handles PROFILE_NO_LONGER_VISIBLE.
func (s *MemStore) ProfileNoLongerVisible(userId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.profileNoLongerVisibleLocked(userId)
}

// ReceivedCPAValues handles RECEIVED_CPA_VALUES.
func (s *MemStore) ReceivedCPAValues(userId string, values map[string]json.RawMessage) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedCPAValuesLocked(userId, values)
}

// ClearCPAValues handles CLEAR_CPA_VALUES.
func (s *MemStore) ClearCPAValues(fieldId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.clearCPAValuesLocked(fieldId)
}

// CurrentUserId returns the id of the current user.
func (s *MemStore) CurrentUserId() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.currentUserIdLocked()
}

// UserById returns a copy of the user with the given id.
func (s *MemStore) UserById(userId string) (model.User, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.userByIdLocked(userId)
}

// UsersByIds returns copies of the stored users among the given ids, in order.
func (s *MemStore) UsersByIds(userIds []string) []model.User {
	s.lock.RLock()
	defer s.lock.RUnlock()
	users := make([]model.User, 0, len(userIds))
	for _, id := range userIds {
		if u, ok := s.userByIdLocked(id); ok {
			users = append(users, u)
		}
	}
	return users
}

// userByLocked returns the first stored user (current user included) matching.
// The caller holds s.lock.
func (s *MemStore) userByLocked(match func(*model.User) bool) (model.User, bool) {
	if s.user != nil && match(s.user) {
		return *s.user, true
	}
	var found model.User
	var ok bool
	s.users.profiles.each(func(_ string, u *model.User) bool {
		if match(u) {
			found, ok = *u, true
			return false
		}
		return true
	})
	return found, ok
}

// UserByUsername returns a copy of the user with the given username.
func (s *MemStore) UserByUsername(username string) (model.User, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.userByLocked(func(u *model.User) bool { return u.Username == username })
}

// UserByEmail returns a copy of the user with the given email.
func (s *MemStore) UserByEmail(email string) (model.User, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.userByLocked(func(u *model.User) bool { return u.Email == email })
}

// userIdsLocked returns the ids of the stored users, current user included.
// The caller holds s.lock.
func (s *MemStore) userIdsLocked() []string {
	ids := make([]string, 0, s.users.profiles.len()+1)
	s.users.profiles.each(func(id string, _ *model.User) bool {
		ids = append(ids, id)
		return true
	})
	if me := s.currentUserIdLocked(); me != "" {
		if _, ok := s.users.profiles.get(me); !ok {
			ids = append(ids, me)
		}
	}
	return ids
}

// UserIds returns the ids of the stored users.
func (s *MemStore) UserIds() []string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.userIdsLocked()
}

// StatusForUserId returns the status (online, away, ...) of the user, if known.
func (s *MemStore) StatusForUserId(userId string) (string, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if st, ok := s.users.statuses.get(userId); ok && st.Status != "" {
		return st.Status, true
	}
	return "", false
}

// IsManualStatusForUserId returns whether the status of the user was set manually.
func (s *MemStore) IsManualStatusForUserId(userId string) (bool, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if st, ok := s.users.statuses.get(userId); ok {
		return st.Manual, true
	}
	return false, false
}

// DndEndTimeForUserId returns the time the DND status of the user expires.
func (s *MemStore) DndEndTimeForUserId(userId string) (int64, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if st, ok := s.users.statuses.get(userId); ok {
		return st.DNDEndTime, true
	}
	return 0, false
}

// LastActivityForUserId returns the time of the last activity of the user.
func (s *MemStore) LastActivityForUserId(userId string) (int64, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if st, ok := s.users.statuses.get(userId); ok {
		return st.LastActivityAt, true
	}
	return 0, false
}

// usersOfIdsLocked returns the stored users among the ids, sorted by username.
// Ids of users that are not stored (dangling) are ignored.
// The caller holds s.lock.
func (s *MemStore) usersOfIdsLocked(ids []string) []model.User {
	users := make([]model.User, 0, len(ids))
	for _, id := range ids {
		if u, ok := s.userByIdLocked(id); ok {
			users = append(users, u)
		}
	}
	slices.SortFunc(users, func(a, b model.User) int { return strings.Compare(a.Username, b.Username) })
	return users
}

// ProfilesInChannel returns the stored users that are stored members of the
// channel. It is derived from the members and the users, not stored.
func (s *MemStore) ProfilesInChannel(channelId string) []model.User {
	s.lock.RLock()
	defer s.lock.RUnlock()
	members := s.channelMembersLocked(channelId)
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.UserId)
	}
	return s.usersOfIdsLocked(ids)
}

// ProfilesInTeam returns the stored users that are stored members of the team.
// It is derived from the members and the users, not stored.
func (s *MemStore) ProfilesInTeam(teamId string) []model.User {
	s.lock.RLock()
	defer s.lock.RUnlock()
	ids := make([]string, 0, len(s.teams.members[teamId]))
	for id := range s.teams.members[teamId] {
		ids = append(ids, id)
	}
	return s.usersOfIdsLocked(ids)
}

// SearchProfilesStartingWithTerm returns the stored users with a username, name,
// nickname or email starting with the term, sorted by username. A leading @ in
// the term is ignored, and an empty term matches every user.
func (s *MemStore) SearchProfilesStartingWithTerm(term string) []model.User {
	s.lock.RLock()
	defer s.lock.RUnlock()
	term = strings.ToLower(strings.TrimPrefix(term, "@"))
	users := s.usersOfIdsLocked(s.userIdsLocked())
	return slices.DeleteFunc(users, func(u model.User) bool {
		for _, f := range []string{u.Username, u.FirstName + " " + u.LastName, u.FirstName, u.LastName, u.Nickname, u.Email} {
			if strings.HasPrefix(strings.ToLower(f), term) {
				return false
			}
		}
		return true
	})
}

// usersReducers returns the reducers of the slice by action type.
func usersReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.UsersReceivedMe: func(s *MemStore, a store.Action) {
			if u, ok := a.Data.(*model.User); ok {
				s.receivedMeLocked(u)
			}
		},
		store.UsersReceivedProfile: func(s *MemStore, a store.Action) {
			if u, ok := a.Data.(*model.User); ok {
				s.receiveProfileLocked(u)
			}
		},
		store.UsersReceivedProfilesList: func(s *MemStore, a store.Action) {
			if users, ok := a.Data.([]*model.User); ok {
				for _, u := range users {
					s.receiveProfileLocked(u)
				}
			}
		},
		store.UsersReceivedStatuses: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(map[string]string); ok {
				s.receivedStatusesLocked(m)
			}
		},
		store.UsersReceivedDndEndTimes: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(map[string]int64); ok {
				s.receivedDndEndTimesLocked(m)
			}
		},
		store.UsersReceivedStatusesIsManual: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(map[string]bool); ok {
				s.receivedStatusesIsManualLocked(m)
			}
		},
		store.UsersReceivedLastActivities: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(map[string]int64); ok {
				s.receivedLastActivitiesLocked(m)
			}
		},
		store.UsersProfileNoLongerVisible: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ProfileNoLongerVisiblePayload); ok {
				s.profileNoLongerVisibleLocked(p.UserId)
			}
		},
		store.UsersReceivedCpaValues: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.CPAValuesPayload); ok {
				s.receivedCPAValuesLocked(p.UserId, p.Values)
			}
		},
		store.UsersClearCpaValues: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ClearCPAValuesPayload); ok {
				s.clearCPAValuesLocked(p.FieldId)
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.users.reset()
		},
	}
}

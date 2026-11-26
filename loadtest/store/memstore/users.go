// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"encoding/json"
	"errors"
	"slices"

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

	if u, ok := s.users.profiles.get(userId); ok {
		user = *u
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
		s.users.profiles.upsert(user.Id, user)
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

	s.users.cpaValues[userID] = values
	return nil
}

func (s *MemStore) GetCPAValues(userID string) map[string]json.RawMessage {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.users.cpaValues[userID]
}

// usersReducers returns the reducers of the slice by action type.
func usersReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}

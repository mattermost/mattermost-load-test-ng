// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"fmt"
	"sync"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost/server/public/model"
)

// MemStore is a simple implementation of MutableUserStore
// which holds all data in memory.
//
// The data is split in slices that mirror the reducers of the webapp Redux
// store (see the file of each slice). The slices share the lock of the store.
type MemStore struct {
	lock   sync.RWMutex
	user   *model.User
	report *model.PerformanceReport

	users               usersState
	teams               teamsState
	general             generalState
	roles               rolesState
	preferences         preferencesState
	channels            channelsState
	categoriesBookmarks categoriesBookmarksState
	posts               postsState
	reactions           reactionsState
	filesEmojis         filesEmojisState
	threads             threadsState
	draftsScheduled     draftsScheduledState
	searchTyping        searchTypingState
}

// New returns a new instance of MemStore with the given config.
// If config is nil, defaults will be used.
func New(config *Config) (*MemStore, error) {
	if config == nil {
		config = &Config{}
		config.SetDefaults()
	}
	if err := config.IsValid(); err != nil {
		return nil, fmt.Errorf("memstore: config validation failed %w", err)
	}

	s := &MemStore{}

	if err := s.setupSlices(config); err != nil {
		return nil, err
	}

	s.Clear()

	return s, nil
}

// setupSlices creates the bounded containers of the slices that need one.
func (s *MemStore) setupSlices(config *Config) error {
	var err error
	if s.users, err = newUsersState(config); err != nil {
		return fmt.Errorf("memstore: users slice creation failed %w", err)
	}
	if s.channels, err = newChannelsState(config); err != nil {
		return fmt.Errorf("memstore: channels slice creation failed %w", err)
	}
	if s.posts, err = newPostsState(config); err != nil {
		return fmt.Errorf("memstore: posts slice creation failed %w", err)
	}
	if s.reactions, err = newReactionsState(config); err != nil {
		return fmt.Errorf("memstore: reactions slice creation failed %w", err)
	}
	if s.threads, err = newThreadsState(config); err != nil {
		return fmt.Errorf("memstore: threads slice creation failed %w", err)
	}
	return nil
}

// carveOuts is the state that survives Clear: the user, which lives in
// MemStore itself, and the entries below.
type carveOuts struct {
	currentTeam         *model.Team
	currentChannel      *model.Channel
	currentChannelStats *model.ChannelStats
	serverVersion       semver.Version
	profileImages       map[string]int
	cpaFields           []*model.PropertyField
}

// retainCurrent captures the state that Clear must preserve.
// The caller holds s.lock.
func (s *MemStore) retainCurrent() carveOuts {
	c := carveOuts{
		currentTeam:    s.teams.current,
		currentChannel: s.channels.current,
		serverVersion:  s.general.serverVersion,
		profileImages:  s.users.profileImages,
		cpaFields:      s.users.cpaFields,
	}
	if s.channels.current != nil {
		c.currentChannelStats = s.channels.stats[s.channels.current.Id]
	}
	return c
}

// restore puts the captured state back after the slices have been reset.
// The caller holds s.lock.
func (c carveOuts) restore(s *MemStore) {
	s.teams.current = c.currentTeam
	s.channels.current = c.currentChannel
	if c.currentChannel != nil && c.currentChannelStats != nil {
		s.channels.stats[c.currentChannel.Id] = c.currentChannelStats
	}
	s.general.serverVersion = c.serverVersion
	if c.profileImages != nil {
		s.users.profileImages = c.profileImages
	}
	s.users.cpaFields = c.cpaFields
}

// Clear resets the store and removes all entries with the exception of the
// user object and state information (current team/channel) which are preserved.
// It is the equivalent of the LOGOUT_SUCCESS action of the webapp: every slice
// is reset, except for the entries kept by retainCurrent.
func (s *MemStore) Clear() {
	s.lock.Lock()
	defer s.lock.Unlock()

	keep := s.retainCurrent()

	s.users.reset()
	s.teams.reset()
	s.general.reset()
	s.roles.reset()
	s.preferences.reset()
	s.channels.reset()
	s.categoriesBookmarks.reset()
	s.posts.reset()
	s.reactions.reset()
	s.filesEmojis.reset()
	s.threads.reset()
	s.draftsScheduled.reset()
	s.searchTyping.reset()
	s.report = &model.PerformanceReport{}

	keep.restore(s)
}

func (s *MemStore) SetPerformanceReport(report *model.PerformanceReport) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.report = report
}

func (s *MemStore) PerformanceReport() (*model.PerformanceReport, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.report == nil {
		return nil, nil
	}

	report := &model.PerformanceReport{
		Version:  s.report.Version,
		ClientID: s.report.ClientID,
		Start:    s.report.Start,
		End:      s.report.End,
	}

	if s.report.Labels != nil {
		report.Labels = make(map[string]string)
	}
	for k, v := range s.report.Labels {
		report.Labels[k] = v
	}

	if s.report.Histograms != nil {
		report.Histograms = make([]*model.MetricSample, len(s.report.Histograms))
	}
	for i, h := range s.report.Histograms {
		report.Histograms[i] = &model.MetricSample{
			Metric: h.Metric,
			Value:  h.Value,
			Labels: h.Labels,
		}
	}

	if s.report.Counters != nil {
		report.Counters = make([]*model.MetricSample, len(s.report.Counters))
	}
	for i, h := range s.report.Counters {
		report.Counters[i] = &model.MetricSample{
			Metric: h.Metric,
			Value:  h.Value,
			Labels: h.Labels,
		}
	}

	return report, nil
}

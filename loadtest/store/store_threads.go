// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// ThreadsReader is the read side of the threads slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type ThreadsReader interface{}

// ThreadsWriter is the write side of the threads slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type ThreadsWriter interface{}

// Payloads of the thread actions (Action.Data). See
// W/reducers/entities/threads for their webapp counterparts.

// ThreadReceived is the payload of RECEIVED_THREAD.
type ThreadReceived struct {
	Thread *ThreadResponseWrapped
	TeamId string
}

// ThreadsReceived is the payload of RECEIVED_THREADS and RECEIVED_UNREAD_THREADS.
type ThreadsReceived struct {
	TeamId  string
	Threads []*ThreadResponseWrapped
}

// ThreadCountsReceived is the payload of RECEIVED_THREAD_COUNTS.
type ThreadCountsReceived struct {
	TeamId string
	Counts ThreadCounts
}

// ThreadReadChanged is the payload of READ_CHANGED_THREAD.
type ThreadReadChanged struct {
	Id                 string
	TeamId             string
	ChannelId          string
	ChannelType        model.ChannelType
	LastViewedAt       int64
	PrevUnreadMentions int64
	NewUnreadMentions  int64
	PrevUnreadReplies  int64
	NewUnreadReplies   int64
	IsUrgent           bool
	// UseStoredPrev makes the reducer take the previous counts and the urgency
	// from the stored thread, if any, instead of the ones above.
	UseStoredPrev bool
}

// ThreadUpdatedFromWebSocket is the payload of THREAD_UPDATED_FROM_WS.
type ThreadUpdatedFromWebSocket struct {
	Thread      *model.ThreadResponse
	TeamId      string
	ChannelType model.ChannelType
	// PrevUnreadMentions and PrevUnreadReplies are used only if HasPrev is
	// set and the thread is not stored.
	PrevUnreadMentions int64
	PrevUnreadReplies  int64
	HasPrev            bool
}

// AllChannelThreadsRead is the payload of ALL_CHANNEL_THREADS_READ.
type AllChannelThreadsRead struct {
	ChannelId string
	TeamId    string
	Timestamp int64
}

// ThreadFollowChanged is the payload of FOLLOW_CHANGED_THREAD.
type ThreadFollowChanged struct {
	Id        string
	TeamId    string
	Following bool
}

// AllTeamThreadsRead is the payload of ALL_TEAM_THREADS_READ.
type AllTeamThreadsRead struct {
	TeamId string
}

// ThreadCountsDecremented is the payload of DECREMENT_THREAD_COUNTS.
type ThreadCountsDecremented struct {
	TeamId      string
	Replies     int64
	Mentions    int64
	ChannelType model.ChannelType
}

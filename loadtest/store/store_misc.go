// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// MiscReader is the read side of the drafts, scheduled posts, search and typing slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type MiscReader interface{}

// MiscWriter is the write side of the drafts, scheduled posts, search and typing slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type MiscWriter interface{}

// Payloads of the actions of the drafts, scheduled posts, search and typing
// slices (Action.Data).

// DraftUpserted is the payload of UPSERT_USER_DRAFT. The store keeps drafts by
// team, so the team is part of the payload.
type DraftUpserted struct {
	TeamId string
	Draft  *model.Draft
}

// DraftDeleted is the payload of DELETE_USER_DRAFT. RootId is empty for the
// draft of a channel.
type DraftDeleted struct {
	TeamId    string
	ChannelId string
	RootId    string
}

// ScheduledPostsReceived is the payload of SCHEDULED_POSTS_RECEIVED.
type ScheduledPostsReceived struct {
	ScheduledPostsByTeamId map[string][]*model.ScheduledPost
	// Prune drops the scheduled posts of the teams that are not in the payload.
	Prune bool
}

// ScheduledPostReceived is the payload of SINGLE_SCHEDULED_POST_RECEIVED and
// SCHEDULED_POST_UPDATED. An empty TeamId means a DM/GM scheduled post.
type ScheduledPostReceived struct {
	ScheduledPost *model.ScheduledPost
	TeamId        string
}

// ScheduledPostDeleted is the payload of SCHEDULED_POST_DELETED.
type ScheduledPostDeleted struct {
	ScheduledPost *model.ScheduledPost
}

// SearchPostsReceived is the payload of RECEIVED_SEARCH_POSTS.
type SearchPostsReceived struct {
	Order         []string
	IsGettingMore bool
}

// SearchPinnedPostsReceived is the payload of RECEIVED_SEARCH_PINNED_POSTS.
type SearchPinnedPostsReceived struct {
	ChannelId string
	Order     []string
}

// TypingReceived is the payload of TYPING and STOPPED_TYPING. Id is the channel
// id, or the root post id for the typing in a thread. Now is a time in milliseconds.
type TypingReceived struct {
	Id     string
	UserId string
	Now    int64
}

// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// Mirrors W/reducers/entities/channels.ts (messageCounts) and
// W/reducers/entities/threads.ts (counts).

// ChannelMessageCount holds the total and root message counts of a channel.
type ChannelMessageCount struct {
	Total int64
	Root  int64
}

// ThreadCounts holds the thread counters of a team.
type ThreadCounts struct {
	Total                     int64
	TotalUnreadThreads        int64
	TotalUnreadMentions       int64
	TotalUnreadUrgentMentions int64
}

// SearchState mirrors W/reducers/entities/search.ts. Only post ids are kept.
type SearchState struct {
	Results []string
	Pinned  map[string][]string // channel id -> pinned post ids
}

// TypingState mirrors W/reducers/entities/typing.ts: for each channel (or
// channel+root post) bucket, the last typing time of each user. Expiry is lazy.
type TypingState map[string]map[string]int64

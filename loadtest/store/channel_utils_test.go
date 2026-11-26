// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func TestCalculateUnreadCount(t *testing.T) {
	muted := model.StringMap{model.MarkUnreadNotifyProp: model.ChannelMarkUnreadMention}
	all := model.StringMap{model.MarkUnreadNotifyProp: model.ChannelMarkUnreadAll}

	tests := []struct {
		name         string
		mc           *ChannelMessageCount
		member       *model.ChannelMember
		crt          bool
		wantMsgs     int64
		wantMentions int64
		wantUnread   bool
	}{
		{name: "nil message count", member: &model.ChannelMember{}},
		{name: "nil member", mc: &ChannelMessageCount{Total: 5, Root: 5}},
		{
			name:     "unread messages, crt off",
			mc:       &ChannelMessageCount{Total: 10, Root: 4},
			member:   &model.ChannelMember{MsgCount: 7, MsgCountRoot: 1, NotifyProps: all},
			wantMsgs: 3, wantUnread: true,
		},
		{
			name:     "unread messages, crt on uses root counts",
			mc:       &ChannelMessageCount{Total: 10, Root: 4},
			member:   &model.ChannelMember{MsgCount: 7, MsgCountRoot: 1, MentionCount: 2, MentionCountRoot: 1},
			crt:      true,
			wantMsgs: 3, wantMentions: 1, wantUnread: true,
		},
		{
			name:         "mentions, crt off",
			mc:           &ChannelMessageCount{Total: 10, Root: 4},
			member:       &model.ChannelMember{MsgCount: 10, MentionCount: 2, MentionCountRoot: 5},
			wantMentions: 2, wantUnread: true,
		},
		{
			name:     "muted channel with messages is not unread",
			mc:       &ChannelMessageCount{Total: 10},
			member:   &model.ChannelMember{MsgCount: 5, NotifyProps: muted},
			wantMsgs: 5,
		},
		{
			name:     "muted channel with mentions is unread",
			mc:       &ChannelMessageCount{Total: 10},
			member:   &model.ChannelMember{MsgCount: 5, MentionCount: 1, NotifyProps: muted},
			wantMsgs: 5, wantMentions: 1, wantUnread: true,
		},
		{
			name:   "read channel",
			mc:     &ChannelMessageCount{Total: 10},
			member: &model.ChannelMember{MsgCount: 10},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs, mentions, unread := CalculateUnreadCount(tt.mc, tt.member, tt.crt)
			require.Equal(t, tt.wantMsgs, msgs)
			require.Equal(t, tt.wantMentions, mentions)
			require.Equal(t, tt.wantUnread, unread)
		})
	}
}

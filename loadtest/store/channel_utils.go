// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// Mirrors W/utils/channel_utils.ts (calculateUnreadCount).

// CalculateUnreadCount returns the number of unread messages and mentions of a
// channel and whether it would be shown as unread in the sidebar. A nil
// message count or member yields all zeros and false.
func CalculateUnreadCount(mc *ChannelMessageCount, member *model.ChannelMember, crtEnabled bool) (msgs, mentions int64, hasUnread bool) {
	if mc == nil || member == nil {
		return 0, 0, false
	}

	if crtEnabled {
		msgs = mc.Root - member.MsgCountRoot
		mentions = member.MentionCountRoot
	} else {
		msgs = mc.Total - member.MsgCount
		mentions = member.MentionCount
	}

	hasUnread = mentions > 0 || (!member.IsChannelMuted() && msgs > 0)
	return msgs, mentions, hasUnread
}

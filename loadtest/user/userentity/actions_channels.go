// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/user"
	"github.com/mattermost/mattermost/server/public/model"
)

// CreateChannel creates and stores a new channel with the given information.
// It returns the channel's id.
func (ue *UserEntity) CreateChannel(channel *model.Channel) (string, error) {
	_, err := ue.getUserFromStore()
	if err != nil {
		return "", err
	}

	channel, _, err = ue.client.CreateChannel(context.Background(), channel)
	if err != nil {
		return "", err
	}

	ue.store.ReceivedChannel(channel)

	return channel.Id, nil
}

// CreateGroupChannel creates and stores a new group channel with the given
// members. It returns the channel's id.
func (ue *UserEntity) CreateGroupChannel(memberIds []string) (string, error) {
	channel, _, err := ue.client.CreateGroupChannel(context.Background(), memberIds)
	if err != nil {
		return "", err
	}

	ue.store.ReceivedChannel(channel)

	return channel.Id, nil
}

// CreateGroupChannel creates and stores a new direct channel with the given
// user. It returns the channel's id.
func (ue *UserEntity) CreateDirectChannel(otherUserId string) (string, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return "", err
	}

	channel, _, err := ue.client.CreateDirectChannel(context.Background(), user.Id, otherUserId)
	if err != nil {
		return "", err
	}

	ue.store.ReceivedChannel(channel)

	return channel.Id, nil
}

// RemoveUserFromChannel removes the specified user from the specified channel.
// It returns whether the user was successfully removed or not.
func (ue *UserEntity) RemoveUserFromChannel(channelId, userId string) error {
	_, err := ue.client.RemoveUserFromChannel(context.Background(), channelId, userId)
	if err != nil {
		return err
	}

	me, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	if userId == me.Id {
		ue.store.LeaveChannel(channelId)
	} else {
		ue.store.ChannelMemberRemoved(channelId, userId)
	}
	return nil
}

// AddChannelMember adds the specified user to the specified channel.
func (ue *UserEntity) AddChannelMember(channelId, userId string) error {
	member, _, err := ue.client.AddChannelMember(context.Background(), channelId, userId)
	if err != nil {
		return err
	}

	ue.receiveChannelMembers(member.UserId, model.ChannelMembers{*member})
	return nil
}

// receiveChannelMembers stores members of the given user. If the user is the
// current one the members are stored as "my" members, like the webapp does.
func (ue *UserEntity) receiveChannelMembers(userId string, members model.ChannelMembers) {
	if me, err := ue.getUserFromStore(); err == nil && me.Id == userId {
		ue.store.ReceivedMyChannelMembers(members, nil)
		return
	}
	ue.store.ReceivedChannelMembers(members)
}

// GetChannel fetches and stores the specified channel.
func (ue *UserEntity) GetChannel(channelId string) error {
	channel, _, err := ue.client.GetChannel(context.Background(), channelId)
	if err != nil {
		return err
	}

	ue.store.ReceivedChannel(channel)
	return nil
}

// GetChannelsForTeam fetches and stores channels in the specified team.
func (ue *UserEntity) GetChannelsForTeam(teamId string, includeDeleted bool) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	channels, _, err := ue.client.GetChannelsForTeamForUser(context.Background(), teamId, user.Id, includeDeleted, "")
	if err != nil {
		return err
	}

	ue.store.ReceivedChannels(channels)
	return nil
}

// GetPublicChannelsForTeam fetches and stores public channels in the
// specified team.
func (ue *UserEntity) GetPublicChannelsForTeam(teamId string, page, perPage int) error {
	channels, _, err := ue.client.GetPublicChannelsForTeam(context.Background(), teamId, page, perPage, "")
	if err != nil {
		return err
	}
	ue.store.ReceivedChannels(channels)
	return nil
}

// SearchChannelsForTeam performs a search for channels in the specified team.
// It returns channels that matches the search.
func (ue *UserEntity) SearchChannelsForTeam(teamId string, search *model.ChannelSearch) ([]*model.Channel, error) {
	channels, _, err := ue.client.SearchChannels(context.Background(), teamId, search)
	if err != nil {
		return nil, err
	}
	return channels, nil
}

// SearchChannels performs a search for channels in all teams for a user.
func (ue *UserEntity) SearchChannels(search *model.ChannelSearch) (model.ChannelListWithTeamData, error) {
	channels, _, err := ue.client.SearchAllChannelsForUser(context.Background(), search.Term)
	if err != nil {
		return nil, err
	}
	return channels, nil
}

// SearchGroupChannels performs a search for group channels.
// It returns channels whose members' usernames match the search term.
func (ue *UserEntity) SearchGroupChannels(search *model.ChannelSearch) ([]*model.Channel, error) {
	channels, _, err := ue.client.SearchGroupChannels(context.Background(), search)
	if err != nil {
		return nil, err
	}
	return channels, nil
}

// GetChannelsForTeamForUser fetches and stores chanels for the specified user in
// the specified team. It returns a list of those channels.
func (ue *UserEntity) GetChannelsForTeamForUser(teamId, userId string, includeDeleted bool) ([]*model.Channel, error) {
	channels, _, err := ue.client.GetChannelsForTeamForUser(context.Background(), teamId, userId, includeDeleted, "")
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedChannels(channels)

	return channels, nil
}

// GetChannelsForUser returns all channels from all teams for a given user.
func (ue *UserEntity) GetChannelsForUser(userID string) ([]*model.Channel, error) {
	channels, _, err := ue.client.GetChannelsForUserWithLastDeleteAt(context.Background(), userID, 0)
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedChannels(channels)

	return channels, nil
}

// ViewChannels performs a channel view for the user.
func (ue *UserEntity) ViewChannel(view *model.ChannelView) (*model.ChannelViewResponse, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return nil, err
	}

	channelViewResponse, _, err := ue.client.ViewChannel(context.Background(), user.Id, view)
	if err != nil {
		return nil, err
	}

	if err := ue.store.SetChannelView(view.ChannelId); err != nil {
		return nil, err
	}

	return channelViewResponse, nil
}

// GetChannelUnread fetches and returns information about the specified channel's unread
// messages.
func (ue *UserEntity) GetChannelUnread(channelId string) (*model.ChannelUnread, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return nil, err
	}

	channelUnreadResponse, _, err := ue.client.GetChannelUnread(context.Background(), channelId, user.Id)
	if err != nil {
		return nil, err
	}

	return channelUnreadResponse, nil
}

// GetChannelMembers fetches and stores channel members for the specified channel.
func (ue *UserEntity) GetChannelMembers(channelId string, page, perPage int) error {
	channelMembers, _, err := ue.client.GetChannelMembers(context.Background(), channelId, page, perPage, "")
	if err != nil {
		return err
	}

	ue.store.ReceivedChannelMembers(channelMembers)
	return nil
}

// GetAllChannelMembersForUser gets all channel memberships for the
// specified user regardless of the team the channels are part of
func (ue *UserEntity) GetAllChannelMembersForUser(userId string) error {
	page := 0
	perPage := 200
	for {
		// Get perPage members from /users/$user_id/channel_members
		membersWithTeamData, _, err := ue.client.GetChannelMembersWithTeamData(context.Background(), userId, page, perPage)
		if err != nil {
			return err
		}

		// Retrieve the embedded ChannelMember struct, we don't store the team data
		plainMembers := make(model.ChannelMembers, len(membersWithTeamData))
		for i, memberWithTeamData := range membersWithTeamData {
			plainMembers[i] = memberWithTeamData.ChannelMember
		}

		// Set the slice of members we got
		ue.receiveChannelMembers(userId, plainMembers)

		// Stop when we get to the last page
		if len(membersWithTeamData) < perPage {
			return nil
		}

		page++
	}

}

// GetChannelMembersForUser gets the channel members for the specified user in
// the specified team.
func (ue *UserEntity) GetChannelMembersForUser(userId, teamId string) error {
	channelMembers, _, err := ue.client.GetChannelMembersForUser(context.Background(), userId, teamId, "")
	if err != nil {
		return err
	}

	ue.receiveChannelMembers(userId, channelMembers)
	return nil
}

// GetChannelMember fetches and stores the channel member for the specified user in
// the specified channel.
func (ue *UserEntity) GetChannelMember(channelId, userId string) error {
	cm, _, err := ue.client.GetChannelMember(context.Background(), channelId, userId, "")
	if err != nil {
		return err
	}

	ue.receiveChannelMembers(userId, model.ChannelMembers{*cm})
	return nil
}

// GetChannelStats fetches statistics for the specified channel.
func (ue *UserEntity) GetChannelStats(channelId string, excludeFileCount bool) error {
	stats, _, err := ue.client.GetChannelStats(context.Background(), channelId, "", excludeFileCount)
	if err != nil {
		return err
	}

	ue.store.ReceivedChannelStats(stats)
	return nil
}

// AutocompleteChannelsForTeam fetches and stores an ordered list of channels for a given
// name in a specified team.
func (ue *UserEntity) AutocompleteChannelsForTeam(teamId, name string) error {
	channelList, _, err := ue.client.AutocompleteChannelsForTeam(context.Background(), teamId, name)
	if err != nil {
		return err
	}

	ue.store.ReceivedChannels(channelList)
	return nil
}

// AutocompleteChannelsForTeamForSearch fetches and stores an ordered list of the
// user's channels autocomplete suggestions. It returns a map of found channel names.
func (ue *UserEntity) AutocompleteChannelsForTeamForSearch(teamId, name string) (map[string]bool, error) {
	channelList, _, err := ue.client.AutocompleteChannelsForTeamForSearch(context.Background(), teamId, name)
	if err != nil {
		return nil, err
	}

	if channelList == nil {
		return nil, errors.New("nil channel list")
	}
	channelsMap := make(map[string]bool, len(channelList))
	for _, u := range channelList {
		channelsMap[u.Name] = true
	}

	ue.store.ReceivedChannels(channelList)
	return channelsMap, nil
}

// SetCurrentChannel sets the given channel as the current channel for the user.
func (ue *UserEntity) SetCurrentChannel(channel *model.Channel) error {
	return ue.store.SetCurrentChannel(channel)
}

// GetSidebarCategories fetches and stores the sidebar categories for an user.
func (ue *UserEntity) GetSidebarCategories(userID, teamID string) error {
	categories, _, err := ue.client.GetSidebarCategoriesForTeamForUser(context.Background(), userID, teamID, "")
	if err != nil {
		return err
	}

	return ue.store.SetCategories(teamID, categories)
}

func (ue *UserEntity) CreateSidebarCategory(userID, teamID string, category *model.SidebarCategoryWithChannels) (*model.SidebarCategoryWithChannels, error) {
	cat, _, err := ue.client.CreateSidebarCategoryForTeamForUser(context.Background(), userID, teamID, category)
	if err != nil {
		return nil, err
	}

	// The client fetches and stores all categories again.
	if err := ue.GetSidebarCategories(userID, teamID); err != nil {
		return nil, err
	}
	return cat, nil
}

func (ue *UserEntity) UpdateSidebarCategory(userID, teamID string, categories []*model.SidebarCategoryWithChannels) error {
	_, _, err := ue.client.UpdateSidebarCategoriesForTeamForUser(context.Background(), userID, teamID, categories)
	if err != nil {
		return err
	}

	// The client fetches and stores all categories again.
	return ue.GetSidebarCategories(userID, teamID)
}

// GetChannelsAndChannelMembersGQL is a method to get channels and channelMember info via GraphQL
func (ue *UserEntity) GetChannelsAndChannelMembersGQL(teamID string, includeDeleted bool, channelsCursor, channelMembersCursor string) (string, string, error) {
	var q struct {
		Channels       []gqlChannel       `json:"channels"`
		ChannelMembers []gqlChannelMember `json:"channelMembers"`
	}
	const perPage = 200

	input := &user.GraphQLInput{
		OperationName: "gqlWebChannelsAndChannelMembers",
		Query: `
			query gqlWebChannelsAndChannelMembers($teamId: String, $perPage: Int!, $channelsCursor: String, $channelMembersCursor: String, $includeDeleted: Boolean) {
				channels(userId: "me", teamId: $teamId, first: $perPage, after: $channelsCursor, includeDeleted: $includeDeleted) {
		            cursor
			        id
			        create_at: createAt
			        update_at: updateAt
			        delete_at: deleteAt
			        team {
			          id
			        }
			        type
			        display_name: displayName
			        name
			        header
			        purpose
			        last_post_at: lastPostAt
			        last_root_post_at: lastRootPostAt
			        total_msg_count: totalMsgCount
			        total_msg_count_root: totalMsgCountRoot
			        creator_id: creatorId
			        scheme_id: schemeId
			        group_constrained: groupConstrained
			        shared
			        props
			        policy_id: policyId
		        }
		        channelMembers(userId: "me", teamId: $teamId, first: $perPage, after: $channelMembersCursor) {
		            cursor
			        channel {
			            id
			        }
			        user {
			            id
			        }
			        roles {
			            id
			            name
			            permissions
			        }
			        last_viewed_at: lastViewedAt
			        msg_count: msgCount
			        msg_count_root: msgCountRoot
			        mention_count: mentionCount
			        mention_count_root: mentionCountRoot
			        urgent_mention_count: urgentMentionCount
			        notify_props: notifyProps
			        last_update_at: lastUpdateAt
			        scheme_admin: schemeAdmin
			        scheme_user: schemeUser
		        }
			}
	`,
		Variables: map[string]interface{}{
			"teamId":               teamID,
			"perPage":              perPage,
			"includeDeleted":       includeDeleted,
			"channelsCursor":       channelsCursor,
			"channelMembersCursor": channelMembersCursor,
		},
	}

	gqlResp, err := ue.getGqlResponse(input)
	if err != nil {
		return "", "", err
	}

	err = json.Unmarshal(gqlResp.Data, &q)
	if err != nil {
		return "", "", err
	}

	// And writing them all back to the store.
	channels, chCursor := convertToTypedChannels(q.Channels)
	cms, cmCursor := convertToTypedChannelMembers(q.ChannelMembers)

	if len(q.Channels) < perPage {
		chCursor = ""
	}

	if len(q.ChannelMembers) < perPage {
		cmCursor = ""
	}

	ue.store.ReceivedChannels(channels)
	// The GraphQL query fetches the members of the current user.
	ue.store.ReceivedMyChannelMembers(cms, nil)

	return chCursor, cmCursor, nil
}

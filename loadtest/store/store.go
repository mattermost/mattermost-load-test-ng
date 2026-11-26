// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"encoding/json"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost/server/public/model"
)

// SelectionType is the selection parameter for a store entity.
type SelectionType uint8

// Defines the membership rules for a store entity.
const (
	SelectMemberOf    SelectionType = 1 << iota // Select all cases where the user is a member.
	SelectNotMemberOf                           // Select cases where the user is not a member.
	SelectNotCurrent                            // When set the selection won't return current team/channel.
	SelectNotPublic                             // Don't include public channels in selection.
	SelectNotPrivate                            // Don't include private channels in selection.
	SelectNotDirect                             // Don't include direct channels in selection.
	SelectNotGroup                              // Don't include group channels in selection.

	SelectAny = SelectMemberOf | SelectNotMemberOf
)

// ThreadResponseWrapped is a client side struct which adds a new computed field
// to store the lastUpdateAt value of all posts in the thread.
type ThreadResponseWrapped struct {
	model.ThreadResponse
	LastUpdateAt int64
}

// UserStore is a read-only interface which provides access to various
// data belonging to a user.
type UserStore interface {
	UsersReader
	TeamsReader
	GeneralReader
	RolesPrefsReader
	ChannelsReader
	PostsReader
	ThreadsReader
	MiscReader

	// Id returns the id for the stored user.
	Id() string
	// Username returns the username for the stored user.
	Username() string
	// Email returns the email for the stored user.
	Email() string
	// Password returns the password for the stored user.
	Password() string

	// Config returns the server configuration settings.
	Config() model.Config
	// ClientConfig returns the partial server configuration settings for logged in user.
	ClientConfig() map[string]string
	// FeatureFlags returns a map of the features flags stored in the client config.
	//
	// Deprecated: use FeatureFlagValue.
	FeatureFlags() map[string]bool
	// Channel returns the channel for the given channelId.
	Channel(channelId string) (*model.Channel, error)
	// Channels returns the channels for a team.
	Channels(teamId string) ([]model.Channel, error)
	// CurrentChannel gets the channel the user is currently viewing.
	CurrentChannel() (*model.Channel, error)
	// ChannelMember returns the ChannelMember for the given channelId and userId.
	//
	// Deprecated: use MyChannelMember.
	ChannelMember(channelId, userId string) (model.ChannelMember, error)
	// ChannelMembers returns a list of members for the specified channel.
	ChannelMembers(channelId string) (model.ChannelMembers, error)
	// ChannelPosts returns all posts for the specified channel.
	//
	// Deprecated: use PostIdsInChannel.
	ChannelPosts(channelId string) ([]*model.Post, error)
	// ChannelPostsSorted returns all posts for specified channel, sorted by CreateAt.
	ChannelPostsSorted(channelId string, asc bool) ([]*model.Post, error)
	// ChannelView returns the timestamp of the last view for the given channelId.
	ChannelView(channelId string) (int64, error)
	// ChannelStats returns statistics for the given channelId.
	ChannelStats(channelId string) (*model.ChannelStats, error)

	// GetUser returns the user for the given userId.
	//
	// Deprecated: use UserById.
	GetUser(userId string) (model.User, error)
	// Users returns all users in the store.
	//
	// Deprecated: use UserIds or UsersByIds.
	Users() ([]model.User, error)

	// Status returns the status for the given userId.
	//
	// Deprecated: use StatusForUserId.
	Status(userId string) (model.Status, error)

	// teams
	// Teams returns the teams a user belong to.
	//
	// Deprecated: use MyTeams.
	Teams() ([]model.Team, error)
	// CurrentTeam gets the currently selected team for the user.
	//
	// Deprecated: use CurrentTeamId and TeamById.
	CurrentTeam() (*model.Team, error)
	// TeamMember returns the TeamMember for the given teamId and userId.
	//
	// Deprecated: use MyTeamMember.
	TeamMember(teamdId, userId string) (model.TeamMember, error)
	// IsTeamMember returns if the user is part of the team.
	IsTeamMember(teamdId, userId string) bool

	// Preferences returns the preferences for the stored user.
	//
	// Deprecated: use PreferencesByCategory or Preference.
	Preferences() (model.Preferences, error)
	// Roles returns the roles of the user.
	//
	// Deprecated: use Role.
	Roles() ([]model.Role, error)

	// Reactions returns the reactions for the specified post.
	//
	// Deprecated: use ReactionsForPost.
	Reactions(postId string) ([]model.Reaction, error)

	// random utils
	// RandomChannel returns a random channel for the given teamId
	// for the current user.
	RandomChannel(teamId string, st SelectionType) (model.Channel, error)
	// RandomTeam returns a random team for the current user.
	RandomTeam(st SelectionType) (model.Team, error)
	// RandomUser returns a random user from the set of users.
	RandomUser() (model.User, error)
	// RandomUsers returns N random users from the set of users.
	RandomUsers(n int) ([]model.User, error)
	// RandomPost returns a random post, whose channel will satisfy
	// the constraints provided by st
	RandomPost(st SelectionType) (model.Post, error)
	// RandomPostForChannel returns a random post for the given channel.
	RandomPostForChannel(channelId string) (model.Post, error)
	// RandomReplyPostForChannel returns a random reply post for the given channel.
	RandomReplyPostForChannel(channelId string) (model.Post, error)
	// RandomPostForChanneByUser returns a random post for the given channel made
	// by the given user.
	RandomPostForChannelByUser(channelId, userId string) (model.Post, error)
	// RandomEmoji returns a random emoji.
	RandomEmoji() (model.Emoji, error)
	// RandomChannelMember returns a random channel member for a channel.
	RandomChannelMember(channelId string) (model.ChannelMember, error)
	// RandomTeamMember returns a random team member for a team.
	RandomTeamMember(teamId string) (model.TeamMember, error)
	// RandomThread returns a random thread.
	RandomThread() (ThreadResponseWrapped, error)
	// RandomCategory returns a random category from a team
	RandomCategory(teamID string) (model.SidebarCategoryWithChannels, error)
	// RandomDraftForTeam returns a random draft of the current user for a team
	RandomDraftForTeam(teamId string) (*model.Draft, error)
	// RandomProperty returns a random property field
	RandomProperty() *model.PropertyField

	// profile
	// ProfileImageLastUpdated returns the etag returned by the server when first
	// fetched, which is the last time the picture was updated, or zero if the
	// image is not stored.
	ProfileImageLastUpdated(userId string) (int, error)

	// posts
	// Post returns the post for the given postId.
	Post(postId string) (*model.Post, error)
	// UserForPost returns the userId for the user who created the specified post.
	UserForPost(postId string) (string, error)
	// FileInfoForPost returns the FileInfo for the specified post, if any.
	FileInfoForPost(postId string) ([]*model.FileInfo, error)
	// PostsIdsSince returns a list of post ids for posts created
	// after a specified timestamp in milliseconds.
	PostsIdsSince(ts int64) ([]string, error)

	// ServerVersion returns the server version
	ServerVersion() semver.Version

	// Threads
	Thread(threadId string) (*ThreadResponseWrapped, error)
	// ThreadsSorted returns all threads, sorted by LastReplyAt
	ThreadsSorted(unreadOnly, asc bool) ([]*ThreadResponseWrapped, error)

	// PostsWithAckRequests returns IDs of the posts that asked for acknowledgment.
	PostsWithAckRequests() ([]string, error)

	// PerformanceReport returns a copy of underlying performance report
	PerformanceReport() (*model.PerformanceReport, error)

	// Channel Bookmarks
	// ChannelBookmarks returns all bookmarks for the specified channel.
	ChannelBookmarks(channelId string) []*model.ChannelBookmarkWithFileInfo

	// SetChannelBookmarks stores the given bookmarks.
	SetChannelBookmarks(bookmarks []*model.ChannelBookmarkWithFileInfo) error

	// AddChannelBookmark stores the bookmark.
	AddChannelBookmark(bookmark *model.ChannelBookmarkWithFileInfo) error

	// UpdateChannelBookmark updates a given bookmark.
	UpdateChannelBookmark(bookmark *model.ChannelBookmarkWithFileInfo) error

	// DeleteChannelBookmark deletes a given bookmarkId.
	DeleteChannelBookmark(bookmarkId string) error

	GetRandomScheduledPost() (*model.ScheduledPost, error)
	DeleteScheduledPost(scheduledPost *model.ScheduledPost)
	UpdateScheduledPost(teamId string, scheduledPost *model.ScheduledPost)

	GetCPAValues(userID string) map[string]json.RawMessage
	SetCPAValues(userID string, values map[string]json.RawMessage) error
	SetCPAFields([]*model.PropertyField) error
	GetCPAFields() []*model.PropertyField
}

// MutableUserStore is a super-set of UserStore which, apart from providing
// read access, also allows to edit the data of a user.
type MutableUserStore interface {
	UserStore
	UsersWriter
	TeamsWriter
	GeneralWriter
	RolesPrefsWriter
	ChannelsWriter
	PostsWriter
	ThreadsWriter
	MiscWriter

	// Dispatch runs the reducers listening to the type of the given action.
	Dispatch(a Action)
	// BatchActions runs all the given actions, holding the store lock once.
	BatchActions(as ...Action)

	// Clear resets the store and removes all entries with the exception of the
	// user object and state information (current team/channel) which are preserved.
	Clear()

	// server
	// SetConfig stores the given configuration settings.
	SetConfig(*model.Config)
	// SetClientConfig stores the given client configuration settings.
	//
	// Deprecated: use ClientConfigReceived.
	SetClientConfig(map[string]string)

	// users
	// SetUser stores the given user.
	//
	// Deprecated: use ReceivedMe.
	SetUser(user *model.User) error
	// User returns the stored user.
	User() (*model.User, error)
	// SetUsers stores the given users.
	//
	// Deprecated: use ReceivedProfilesList.
	SetUsers(users []*model.User) error

	// statuses
	// SetStatus stores the status for the given userId.
	//
	// Deprecated: use ReceivedStatuses.
	SetStatus(userId string, status *model.Status) error

	// drafts
	// SetDraft stores the draft for the given teamId, and channelId or rootId.
	SetDraft(teamId, id string, draft *model.Draft) error
	// SetDrafts stores the given drafts.
	SetDrafts(teamId string, drafts []*model.Draft) error
	// DeleteDraft removes the draft of the given channel, or of the given
	// thread if rootId is set, from the given team.
	DeleteDraft(teamId, channelId, rootId string) error

	// scheduled posts
	SetScheduledPost(teamId string, scheduledPost *model.ScheduledPost) error

	// posts
	// SetPost stores the given post.
	//
	// Deprecated: use ReceivedPost.
	SetPost(post *model.Post) error
	// DeletePost deletes the specified post.
	//
	// Deprecated: use PostRemoved.
	DeletePost(postId string) error
	// SetPosts stores the given posts.
	//
	// Deprecated: use ReceivedPosts.
	SetPosts(posts []*model.Post) error

	// reactions
	// SetReaction stores the given reaction.
	//
	// Deprecated: use ReceivedReaction.
	SetReaction(reaction *model.Reaction) error
	// DeleteReaction deletes the given reaction.
	// It returns whether or not the reaction was deleted.
	//
	// Deprecated: use ReactionDeleted.
	DeleteReaction(reaction *model.Reaction) (bool, error)

	// preferences
	// Preferences stores the preferences for the stored user.
	//
	// Deprecated: use ReceivedPreferences.
	SetPreferences(preferences model.Preferences) error

	// channels
	//
	// Deprecated: use ReceivedChannel.
	SetChannel(channel *model.Channel) error
	// SetChannels adds the given channels to the store.
	//
	// Deprecated: use ReceivedChannels.
	SetChannels(channels []*model.Channel) error
	// SetCurrentChannel stores the channel the user is currently viewing.
	//
	// Deprecated: use SelectChannel.
	SetCurrentChannel(channel *model.Channel) error
	// SetChannelView marks the given channel as viewed and updates the store with the
	// current timestamp.
	SetChannelView(channelId string) error
	// SetChannelMembers stores the given channel members in the store.
	//
	// Deprecated: use ReceivedChannelMembers.
	SetChannelMembers(channelMembers model.ChannelMembers) error
	// SetChannelMember stores the given channel member.
	//
	// Deprecated: use ReceivedChannelMember.
	SetChannelMember(channelId string, channelMember *model.ChannelMember) error
	// RemoveChannelMember removes the channel member for the specified channel and user.
	//
	// Deprecated: use ChannelMemberRemoved.
	RemoveChannelMember(channelId string, userId string) error
	// SetChannelStats stores statistics for the given channelId.
	SetChannelStats(channelId string, stats *model.ChannelStats) error

	// teams
	//
	// Deprecated: use ReceivedTeam.
	SetTeam(team *model.Team) error
	// Team returns the team for the given teamId.
	Team(teamId string) (*model.Team, error)
	// SetTeams stores the given teams.
	//
	// Deprecated: use ReceivedTeamsList.
	SetTeams(teams []*model.Team) error
	// SetCurrentTeam sets the currently selected team for the user.
	//
	// Deprecated: use SelectTeam.
	SetCurrentTeam(team *model.Team) error
	// SetTeamMember stores the given team member.
	//
	// Deprecated: use ReceivedMyTeamMember.
	SetTeamMember(teamId string, teamMember *model.TeamMember) error
	// RemoveTeamMember removes the team member for the specified team and user..
	//
	// Deprecated: use RemoveMemberFromTeam.
	RemoveTeamMember(teamId, memberId string) error
	// SetTeamMembers stores the given team members.
	//
	// Deprecated: use ReceivedMyTeamMembers.
	SetTeamMembers(teamId string, teamMember []*model.TeamMember) error

	// roles
	// SetRoles stores the given roles.
	//
	// Deprecated: use ReceivedRoles.
	SetRoles(roles []*model.Role) error

	// emoji
	// SetEmojis stores the given emojis.
	//
	// Deprecated: use ReceivedCustomEmojis.
	SetEmojis(emoji []*model.Emoji) error

	// license
	// SetLicense stores the given license in the store.
	//
	// Deprecated: use ClientLicenseReceived.
	SetLicense(license map[string]string) error

	// profile
	// SetProfileImage sets as stored the profile image for the given user.
	SetProfileImage(userId string, lastPictureUpdate int) error

	// SetServerVersion sets the server version string.
	//
	// Deprecated: use ReceivedServerVersion.
	SetServerVersion(version semver.Version) error

	// Threads
	// SetThreads stores the given posts.
	SetThreads(threads []*ThreadResponseWrapped) error
	// MarkAllThreadsInTeamAsRead marks all threads in the given team as read
	MarkAllThreadsInTeamAsRead(teamId string) error
	// SetThreadLastUpdateAt sets the lastUpdateAt of a given thread.
	SetThreadLastUpdateAt(threadID string, lastUpdateAt int64) error

	// SidebarCategories
	SetCategories(teamID string, sidebarCategories *model.OrderedSidebarCategories) error

	// ClientPerformance
	SetPerformanceReport(report *model.PerformanceReport)
}

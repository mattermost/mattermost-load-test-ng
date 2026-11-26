// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// PostsInChannelPayload is the data of RECEIVED_POSTS_IN_CHANNEL.
type PostsInChannelPayload struct {
	ChannelId string
	// Order holds the post ids, newest first.
	Order []string
}

// PostsInThreadPayload is the data of RECEIVED_POSTS_IN_THREAD.
type PostsInThreadPayload struct {
	RootId string
	// Order holds the ids of the replies.
	Order []string
}

// PostPinnedChangedPayload is the data of POST_PINNED_CHANGED.
type PostPinnedChangedPayload struct {
	PostId   string
	IsPinned bool
	UpdateAt int64
}

// FilesForPostPayload is the data of RECEIVED_FILES_FOR_POST.
type FilesForPostPayload struct {
	PostId string
	Files  []*model.FileInfo
}

// PostsReader is the read side of the posts, reactions, files and emojis slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type PostsReader interface {
	// PostIdsInChannel returns the ids of the stored posts of the channel,
	// newest first. It returns false if the post order is not tracked or
	// nothing is known for the channel.
	PostIdsInChannel(channelId string) ([]string, bool)
	// PostsForThread returns the stored root post and replies of the thread,
	// newest first. It returns false if none of them is stored.
	PostsForThread(rootId string) ([]*model.Post, bool)
	// MostRecentPostIdInChannel returns the id of the newest stored post of the channel.
	MostRecentPostIdInChannel(channelId string) (string, bool)
	// ReactionsForPost returns the reactions of the post. It returns false if
	// the post has none.
	ReactionsForPost(postId string) ([]model.Reaction, bool)
}

// PostsWriter is the write side of the posts, reactions, files and emojis slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type PostsWriter interface {
	// ReceivedPost handles RECEIVED_POST.
	ReceivedPost(post *model.Post)
	// ReceivedNewPost handles RECEIVED_NEW_POST.
	ReceivedNewPost(post *model.Post)
	// ReceivedPosts handles RECEIVED_POSTS.
	ReceivedPosts(list *model.PostList)
	// ReceivedPostsInChannel handles RECEIVED_POSTS_IN_CHANNEL.
	ReceivedPostsInChannel(channelId string, order []string)
	// ReceivedPostsInThread handles RECEIVED_POSTS_IN_THREAD.
	ReceivedPostsInThread(rootId string, order []string)
	// PostDeleted handles POST_DELETED (soft delete).
	PostDeleted(post *model.Post)
	// PostRemoved handles POST_REMOVED (hard delete).
	PostRemoved(post *model.Post)
	// PostPinnedChanged handles POST_PINNED_CHANGED.
	PostPinnedChanged(postId string, isPinned bool, updateAt int64)
	// ReceivedReaction handles RECEIVED_REACTION.
	ReceivedReaction(reaction *model.Reaction)
	// ReactionDeleted handles REACTION_DELETED.
	ReactionDeleted(reaction *model.Reaction)
	// ReceivedFilesForPost handles RECEIVED_FILES_FOR_POST.
	ReceivedFilesForPost(postId string, files []*model.FileInfo)
	// ReceivedCustomEmoji handles RECEIVED_CUSTOM_EMOJI.
	ReceivedCustomEmoji(emoji *model.Emoji)
	// ReceivedCustomEmojis handles RECEIVED_CUSTOM_EMOJIS.
	ReceivedCustomEmojis(emojis []*model.Emoji)
}

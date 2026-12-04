// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"context"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// CreatePost creates and stores a new post made by the user.
func (ue *UserEntity) CreatePost(post *model.Post) (string, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return "", err
	}

	post.PendingPostId = model.NewId()
	post.UserId = user.Id

	post, _, err = ue.client.CreatePost(context.Background(), post)
	if err != nil {
		return "", err
	}

	ue.store.ReceivedNewPost(post)

	return post.Id, nil
}

// PatchPost modifies a post for the given postId and stores the updated result.
func (ue *UserEntity) PatchPost(postId string, patch *model.PostPatch) (string, error) {
	post, _, err := ue.client.PatchPost(context.Background(), postId, patch)
	if err != nil {
		return "", err
	}

	ue.store.ReceivedPost(post)

	return post.Id, nil
}

// DeletePost deletes a post for the given postId.
func (ue *UserEntity) DeletePost(postId string) error {
	_, err := ue.client.DeletePost(context.Background(), postId)
	if err != nil {
		return err
	}

	// The channel and root ids let the other slices drop their coupled data.
	removed, err := ue.store.Post(postId)
	if err != nil {
		removed = &model.Post{Id: postId}
	}
	ue.store.PostRemoved(removed)

	return nil
}

// SearchPosts performs a search for posts in the given teamId with the given terms.
func (ue *UserEntity) SearchPosts(teamId, terms string, isOrSearch bool) (*model.PostList, error) {
	postList, _, err := ue.client.SearchPosts(context.Background(), teamId, terms, isOrSearch)
	if err != nil {
		return nil, err
	}
	if postList != nil {
		ue.store.BatchActions(
			store.Action{Type: store.PostsReceivedPosts, Data: postList},
			store.Action{Type: store.SearchReceivedSearchPosts, Data: &store.SearchPostsReceived{Order: postList.Order}},
		)
	}
	return postList, nil
}

// storePostList stores the posts of the list and the order of the ones of the channel.
func (ue *UserEntity) storePostList(channelId string, postList *model.PostList) {
	ue.store.BatchActions(
		store.Action{Type: store.PostsReceivedPosts, Data: postList},
		store.Action{Type: store.PostsReceivedPostsInChannel, Data: &store.PostsInChannelPayload{ChannelId: channelId, Order: postList.Order}},
	)
}

// GetPostsForChannel fetches and stores posts in a given channelId.
func (ue *UserEntity) GetPostsForChannel(channelId string, page, perPage int, collapsedThreads bool) error {
	postList, _, err := ue.client.GetPostsForChannel(context.Background(), channelId, page, perPage, "", collapsedThreads, false)
	if err != nil {
		return err
	}
	if postList == nil || len(postList.Posts) == 0 {
		return nil
	}
	ue.storePostList(channelId, postList)
	return nil
}

// GetPostsBefore fetches and stores posts in a given channelId that were made before
// a given postId. It returns a list of posts ids.
func (ue *UserEntity) GetPostsBefore(channelId, postId string, page, perPage int, collapsedThreads bool) ([]string, error) {
	postList, _, err := ue.client.GetPostsBefore(context.Background(), channelId, postId, page, perPage, "", collapsedThreads, false)
	if err != nil {
		return nil, err
	}
	if postList == nil || len(postList.Posts) == 0 {
		return nil, nil
	}

	ue.storePostList(channelId, postList)
	return postList.Order, nil
}

// GetPostsAfter fetches and stores posts in a given channelId that were made after
// a given postId.
func (ue *UserEntity) GetPostsAfter(channelId, postId string, page, perPage int, collapsedThreads bool) error {
	postList, _, err := ue.client.GetPostsAfter(context.Background(), channelId, postId, page, perPage, "", collapsedThreads, false)
	if err != nil {
		return err
	}
	if postList == nil || len(postList.Posts) == 0 {
		return nil
	}
	ue.storePostList(channelId, postList)
	return nil
}

// GetPostsSince fetches and stores posts in a given channelId that were made
// since the given time. It returns a list of posts ids.
func (ue *UserEntity) GetPostsSince(channelId string, time int64, collapsedThreads bool) ([]string, error) {
	postList, _, err := ue.client.GetPostsSince(context.Background(), channelId, time, collapsedThreads)
	if err != nil {
		return nil, err
	}
	if postList == nil || len(postList.Posts) == 0 {
		return nil, nil
	}

	ue.storePostList(channelId, postList)
	return postList.Order, nil
}

// GetPinnedPosts fetches and returns pinned posts in a given channelId.
func (ue *UserEntity) GetPinnedPosts(channelId string) (*model.PostList, error) {
	postList, _, err := ue.client.GetPinnedPosts(context.Background(), channelId, "")
	if err != nil {
		return nil, err
	}
	return postList, nil
}

// GetPostsAroundLastUnread fetches and stores the posts made around last
// unread in a given channelId. It returns a list of posts ids.
func (ue *UserEntity) GetPostsAroundLastUnread(channelId string, limitBefore, limitAfter int, collapsedThreads bool) ([]string, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return nil, err
	}

	postList, _, err := ue.client.GetPostsAroundLastUnread(context.Background(), user.Id, channelId, limitBefore, limitAfter, collapsedThreads)
	if err != nil {
		return nil, err
	}
	if postList == nil || len(postList.Posts) == 0 {
		return nil, nil
	}

	ue.storePostList(channelId, postList)
	return postList.Order, nil
}

// UploadFile uploads the given data in the specified channel.
func (ue *UserEntity) UploadFile(data []byte, channelId, filename string) (*model.FileUploadResponse, error) {
	fresp, _, err := ue.client.UploadFile(context.Background(), data, channelId, filename)
	if err != nil {
		return nil, err
	}

	return fresp, nil
}

// GetFileInfosForPost returns file information for the specified post.
func (ue *UserEntity) GetFileInfosForPost(postId string) ([]*model.FileInfo, error) {
	infos, _, err := ue.client.GetFileInfosForPost(context.Background(), postId, "")
	if err != nil {
		return nil, err
	}
	ue.store.ReceivedFilesForPost(postId, infos)
	return infos, nil
}

// GetFileThumbnail fetches the thumbnail for the specified file.
func (ue *UserEntity) GetFileThumbnail(fileId string) error {
	_, _, err := ue.client.GetFileThumbnail(context.Background(), fileId)
	if err != nil {
		return err
	}
	return nil
}

// GetFilePreview fetches the preview for the specified file.
func (ue *UserEntity) GetFilePreview(fileId string) error {
	_, _, err := ue.client.GetFilePreview(context.Background(), fileId)
	if err != nil {
		return err
	}

	return nil
}

// SaveReaction stores the given reaction.
func (ue *UserEntity) SaveReaction(reaction *model.Reaction) error {
	r, _, err := ue.client.SaveReaction(context.Background(), reaction)
	if err != nil {
		return err
	}

	ue.store.ReceivedReaction(r)
	return nil
}

// DeleteReaction deletes the given reaction.
func (ue *UserEntity) DeleteReaction(reaction *model.Reaction) error {
	_, err := ue.client.DeleteReaction(context.Background(), reaction)
	if err != nil {
		return err
	}

	ue.store.ReactionDeleted(reaction)

	return nil
}

func (ue *UserEntity) CreatePostReminder(userID, postID string, targetTime int64) error {
	_, err := ue.client.SetPostReminder(context.Background(), &model.PostReminder{
		TargetTime: targetTime,
		PostId:     postID,
		UserId:     userID,
	})
	if err != nil {
		return err
	}
	return nil
}

// AckToPost acknowledges a post.
func (ue *UserEntity) AckToPost(userID, postID string) error {
	_, _, err := ue.client.AcknowledgePost(context.Background(), postID, userID)
	return err
}

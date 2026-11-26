// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"context"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// GetUserThreads fetches and stores the threads of the user in the given team,
// together with the thread counts of the team.
func (ue *UserEntity) GetUserThreads(teamId string, options *model.GetUserThreadsOpts) ([]*store.ThreadResponseWrapped, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return nil, err
	}
	threads, _, err := ue.client.GetUserThreads(context.Background(), user.Id, teamId, *options)
	if err != nil {
		return nil, err
	}

	tWrapped := make([]*store.ThreadResponseWrapped, len(threads.Threads))
	for i := range threads.Threads {
		tWrapped[i] = &store.ThreadResponseWrapped{
			ThreadResponse: *threads.Threads[i],
		}
	}

	// Like the webapp: the counts are only stored by a totals-only request,
	// and a thread list never overwrites them.
	if options.TotalsOnly {
		ue.store.Dispatch(store.Action{Type: store.ThreadsReceivedThreadCounts, Data: &store.ThreadCountsReceived{
			TeamId: teamId,
			Counts: store.ThreadCounts{
				Total:                     threads.Total,
				TotalUnreadThreads:        threads.TotalUnreadThreads,
				TotalUnreadMentions:       threads.TotalUnreadMentions,
				TotalUnreadUrgentMentions: threads.TotalUnreadUrgentMentions,
			},
		}})
		return tWrapped, nil
	}

	threadsType := store.ThreadsReceivedThreads
	if options.Unread {
		threadsType = store.ThreadsReceivedUnreadThreads
	}
	ue.store.Dispatch(store.Action{Type: threadsType, Data: &store.ThreadsReceived{TeamId: teamId, Threads: tWrapped}})

	return tWrapped, nil
}

// UpdateThreadFollow updates the follow state of the given thread
func (ue *UserEntity) UpdateThreadFollow(teamId, threadId string, state bool) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	_, err = ue.client.UpdateThreadFollowForUser(context.Background(), user.Id, teamId, threadId, state)
	if err != nil {
		return err
	}

	ue.store.Dispatch(store.Action{
		Type: store.ThreadsFollowChangedThread,
		Data: &store.ThreadFollowChanged{Id: threadId, TeamId: teamId, Following: state},
	})
	return nil
}

// UpdateThreadLastUpdateAt updates the lastUpdateAt of the given thread
func (ue *UserEntity) UpdateThreadLastUpdateAt(threadId string, lastUpdateAt int64) error {
	return ue.store.SetThreadLastUpdateAt(threadId, lastUpdateAt)
}

// GetPostThread gets a post with all the other posts in the same thread.
func (ue *UserEntity) GetPostThreadWithOpts(threadId, etag string, opts model.GetPostsOptions) ([]string, bool, error) {
	postList, _, err := ue.client.GetPostThreadWithOpts(context.Background(), threadId, "", opts)
	if err != nil {
		return nil, false, err
	}
	if postList == nil || len(postList.Posts) == 0 {
		return nil, false, nil
	}

	var hasNext bool
	if postList.HasNext != nil {
		hasNext = *postList.HasNext
	} else {
		hasNext = false
	}

	ue.store.BatchActions(
		store.Action{Type: store.PostsReceivedPosts, Data: postList},
		store.Action{Type: store.PostsReceivedPostsInThread, Data: &store.PostsInThreadPayload{RootId: threadId, Order: postList.Order}},
	)
	return postList.Order, hasNext, nil
}

// MarkAllThreadsInTeamAsRead marks all threads in the given team as read
func (ue *UserEntity) MarkAllThreadsInTeamAsRead(teamId string) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	_, err = ue.client.UpdateThreadsReadForUser(context.Background(), user.Id, teamId)
	if err != nil {
		return err
	}

	// Keep threads in our local store in sync
	ue.store.Dispatch(store.Action{
		Type: store.ThreadsAllTeamThreadsRead,
		Data: &store.AllTeamThreadsRead{TeamId: teamId},
	})
	return nil
}

func (ue *UserEntity) UpdateThreadRead(teamId, threadId string, timestamp int64) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}
	thread, _, err := ue.client.UpdateThreadReadForUser(context.Background(), user.Id, teamId, threadId, timestamp)
	if err != nil {
		return err
	}

	// Like markThreadAsRead in the webapp: apply the new unread counts. The
	// previous counts are taken by the reducer from the stored thread, if any.
	p := &store.ThreadReadChanged{
		Id:                threadId,
		TeamId:            teamId,
		LastViewedAt:      timestamp,
		NewUnreadMentions: thread.UnreadMentions,
		NewUnreadReplies:  thread.UnreadReplies,
		IsUrgent:          thread.IsUrgent,
		UseStoredPrev:     true,
	}
	if thread.Post != nil {
		p.ChannelId = thread.Post.ChannelId
		p.ChannelType = ue.channelType(p.ChannelId)
	}
	ue.store.Dispatch(store.Action{Type: store.ThreadsReadChangedThread, Data: p})
	return nil
}

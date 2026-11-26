package userentity

import (
	"context"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

func (ue *UserEntity) CreateScheduledPost(teamId string, scheduledPost *model.ScheduledPost) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}

	scheduledPost.UserId = user.Id
	createdScheduledPost, _, err := ue.client.CreateScheduledPost(context.Background(), scheduledPost)
	if err != nil {
		return err
	}

	ue.store.Dispatch(store.Action{
		Type: store.ScheduledPostsSingleScheduledPostReceived,
		Data: &store.ScheduledPostReceived{TeamId: teamId, ScheduledPost: createdScheduledPost},
	})

	return nil
}

func (ue *UserEntity) UpdateScheduledPost(teamId string, scheduledPost *model.ScheduledPost) error {
	user, err := ue.getUserFromStore()
	if err != nil {
		return err
	}

	scheduledPost.UserId = user.Id
	updatedScheduledPost, _, err := ue.client.UpdateScheduledPost(context.Background(), scheduledPost)
	if err != nil {
		return err
	}

	ue.store.Dispatch(store.Action{
		Type: store.ScheduledPostsScheduledPostUpdated,
		Data: &store.ScheduledPostReceived{TeamId: teamId, ScheduledPost: updatedScheduledPost},
	})

	return nil
}

func (ue *UserEntity) DeleteScheduledPost(scheduledPost *model.ScheduledPost) error {
	_, _, err := ue.client.DeleteScheduledPost(context.Background(), scheduledPost.Id)
	if err != nil {
		return err
	}

	ue.store.Dispatch(store.Action{
		Type: store.ScheduledPostsScheduledPostDeleted,
		Data: &store.ScheduledPostDeleted{ScheduledPost: scheduledPost},
	})

	return nil
}

func (ue *UserEntity) GetTeamScheduledPosts(teamID string) error {
	scheduledPostsByTeam, _, err := ue.client.GetUserScheduledPosts(context.Background(), teamID, true)
	if err != nil {
		return err
	}

	// The posts of the team and the direct ones are stored under the team.
	var all []*model.ScheduledPost
	for _, scheduledPosts := range scheduledPostsByTeam {
		all = append(all, scheduledPosts...)
	}

	ue.store.Dispatch(store.Action{
		Type: store.ScheduledPostsScheduledPostsReceived,
		Data: &store.ScheduledPostsReceived{ScheduledPostsByTeamId: map[string][]*model.ScheduledPost{teamID: all}},
	})

	return nil
}

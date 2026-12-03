// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userpool

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"slices"
	"strings"
	"sync"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// The maximum number of users added to a team in a single request.
	teamMembersBatchSize = 200
	// The maximum number of users added to a channel in a single request.
	channelMembersBatchSize = 500
)

// teamPlan describes the channels the created users join in a team.
type teamPlan struct {
	// The number of channels each created user joins, including the ones
	// joined automatically when joining the team.
	numChannels int
	// The number of sampled members of each channel, which is the weight of
	// the channel when picking the ones a created user joins.
	popularity map[string]int
}

// newUsernames returns n usernames with the given prefix that aren't taken
// by any of the users, either as a username or as the local part of the
// email.
func newUsernames(prefix string, users []*model.User, n int) []string {
	taken := make(map[string]bool, len(users)*2)
	for _, u := range users {
		taken[strings.ToLower(u.Username)] = true
		taken[strings.ToLower(u.Email)] = true
	}

	names := make([]string, 0, n)
	for i := 1; len(names) < n; i++ {
		name := fmt.Sprintf("%s-%d", prefix, i)
		if taken[name] || taken[name+"@example.com"] {
			continue
		}
		names = append(names, name)
	}
	return names
}

// createUsers creates n users and adds them to inv.Users.
func (s *Seeder) createUsers(ctx context.Context, inv *Inventory, n int) ([]*model.User, error) {
	if n == 0 {
		return nil, nil
	}
	mlog.Info("userpool: creating users", mlog.Int("count", n))

	var (
		mu      sync.Mutex
		created []*model.User
	)
	err := forEach(ctx, s.cfg.Concurrency, "creating users", newUsernames(s.cfg.NewUsersPrefix, inv.Users, n), func(ctx context.Context, name string) error {
		user, _, err := s.client.CreateUser(ctx, &model.User{
			Username:      name,
			Email:         name + "@example.com",
			Password:      s.cfg.Password,
			EmailVerified: true,
		})
		if err != nil {
			return fmt.Errorf("failed to create user %q: %w", name, err)
		}
		mu.Lock()
		created = append(created, user)
		mu.Unlock()
		return nil
	})
	// Keep the users created before a failure, so that they're accounted for.
	slices.SortFunc(created, func(a, b *model.User) int { return cmp.Compare(a.Username, b.Username) })
	inv.Users = append(inv.Users, created...)
	return created, err
}

// planMemberships samples the channel memberships of the existing users
// that the load-test can log in as, in every team.
func (s *Seeder) planMemberships(ctx context.Context, inv *Inventory) (map[string]*teamPlan, error) {
	plans := make(map[string]*teamPlan, len(inv.Teams))
	for _, team := range inv.Teams {
		channels, err := s.teamChannels(ctx, team.Id)
		if err != nil {
			return nil, err
		}

		var candidates []string
		for _, u := range inv.Users {
			if inv.exclusionReason(u) == "" && slices.Contains(inv.UserTeams[u.Id], team.Id) {
				candidates = append(candidates, u.Id)
			}
		}
		rand.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
		sample := candidates[:min(len(candidates), s.cfg.SampleSize)]

		var mu sync.Mutex
		plan := &teamPlan{popularity: map[string]int{}}
		counts := make([]int, 0, len(sample))
		err = forEach(ctx, s.cfg.Concurrency, "sampling channel memberships", sample, func(ctx context.Context, userID string) error {
			members, _, err := s.client.GetChannelMembersForUser(ctx, userID, team.Id, "")
			if err != nil {
				return fmt.Errorf("failed to get channel memberships of user %q: %w", userID, err)
			}
			mu.Lock()
			defer mu.Unlock()
			count := 0
			for _, m := range members {
				// The memberships include direct and group messages.
				if channels[m.ChannelId] {
					plan.popularity[m.ChannelId]++
					count++
				}
			}
			counts = append(counts, count)
			return nil
		})
		if err != nil {
			return nil, err
		}
		plan.numChannels = median(counts)
		plans[team.Id] = plan

		mlog.Info("userpool: sampled channel memberships",
			mlog.String("team", team.Name),
			mlog.Int("channels", len(channels)),
			mlog.Int("sampled_users", len(sample)),
			mlog.Int("median_channels_per_user", plan.numChannels),
		)
	}
	return plans, nil
}

// teamChannels returns the IDs of the public and private channels of a team.
func (s *Seeder) teamChannels(ctx context.Context, teamID string) (map[string]bool, error) {
	ids := map[string]bool{}
	for _, list := range []func(context.Context, string, int, int, string) ([]*model.Channel, *model.Response, error){
		s.client.GetPublicChannelsForTeam,
		s.client.GetPrivateChannelsForTeam,
	} {
		for page := 0; ; page++ {
			channels, _, err := list(ctx, teamID, page, perPage, "")
			if err != nil {
				return nil, fmt.Errorf("userpool: failed to get channels of team %q: %w", teamID, err)
			}
			for _, c := range channels {
				if c.DeleteAt == 0 {
					ids[c.Id] = true
				}
			}
			if len(channels) < perPage {
				break
			}
		}
	}
	return ids, nil
}

func median(values []int) int {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	return sorted[len(sorted)/2]
}

// pickChannels picks n distinct channels, each with a probability
// proportional to its popularity (weighted sampling without replacement).
func pickChannels(r *rand.Rand, popularity map[string]int, n int) []string {
	type key struct {
		id  string
		key float64
	}
	keys := make([]key, 0, len(popularity))
	for id, weight := range popularity {
		if weight <= 0 {
			continue
		}
		// Efraimidis-Spirakis: the n largest u^(1/w) form a weighted sample.
		keys = append(keys, key{id: id, key: math.Pow(r.Float64(), 1/float64(weight))})
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := cmp.Compare(b.key, a.key); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})

	picked := make([]string, 0, min(n, len(keys)))
	for _, k := range keys[:min(n, len(keys))] {
		picked = append(picked, k.id)
	}
	return picked
}

// addMemberships spreads the created users evenly among the teams, and
// makes them members of the channels picked according to the team plans. It
// records the team memberships in inv.UserTeams.
func (s *Seeder) addMemberships(ctx context.Context, inv *Inventory, plans map[string]*teamPlan, created []*model.User) error {
	type batch struct {
		id      string // team or channel ID
		userIDs []string
	}

	teamUsers := make(map[string][]string, len(inv.Teams))
	for i, u := range created {
		teamID := inv.Teams[i%len(inv.Teams)].Id
		teamUsers[teamID] = append(teamUsers[teamID], u.Id)
	}

	var teamBatches []batch
	channelUsers := map[string][]string{}
	r := rand.New(rand.NewSource(rand.Int63()))
	for _, team := range inv.Teams {
		userIDs := teamUsers[team.Id]
		for chunk := range slices.Chunk(userIDs, teamMembersBatchSize) {
			teamBatches = append(teamBatches, batch{id: team.Id, userIDs: chunk})
		}
		plan := plans[team.Id]
		for _, userID := range userIDs {
			for _, channelID := range pickChannels(r, plan.popularity, plan.numChannels) {
				channelUsers[channelID] = append(channelUsers[channelID], userID)
			}
		}
	}

	mlog.Info("userpool: adding created users to teams", mlog.Int("teams", len(teamUsers)))
	err := forEach(ctx, s.cfg.Concurrency, "adding users to teams", teamBatches, func(ctx context.Context, b batch) error {
		if _, _, err := s.client.AddTeamMembers(ctx, b.id, b.userIDs); err != nil {
			return fmt.Errorf("failed to add %d users to team %q: %w", len(b.userIDs), b.id, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for teamID, userIDs := range teamUsers {
		for _, userID := range userIDs {
			inv.UserTeams[userID] = append(inv.UserTeams[userID], teamID)
		}
	}

	var channelBatches []batch
	for _, channelID := range slices.Sorted(maps.Keys(channelUsers)) {
		for chunk := range slices.Chunk(channelUsers[channelID], channelMembersBatchSize) {
			channelBatches = append(channelBatches, batch{id: channelID, userIDs: chunk})
		}
	}
	mlog.Info("userpool: adding created users to channels", mlog.Int("channels", len(channelUsers)))
	return forEach(ctx, s.cfg.Concurrency, "adding users to channels", channelBatches, func(ctx context.Context, b batch) error {
		if _, _, err := s.client.AddChannelMembers(ctx, b.id, "", b.userIDs); err != nil {
			return fmt.Errorf("failed to add %d users to channel %q: %w", len(b.userIDs), b.id, err)
		}
		return nil
	})
}

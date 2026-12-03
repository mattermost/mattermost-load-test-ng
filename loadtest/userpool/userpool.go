// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Package userpool prepares the existing users of the target instance so
// that the load-test can log in as them instead of signing up new ones: it
// tops up the number of users, makes the new ones members of teams and
// channels like the existing ones, and sets a known password for every user
// the load-test logs in as.
package userpool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// The maximum page size of the users, teams, team members and channels
	// API endpoints.
	perPage = 200
	// The maximum number of errors reported when a batch of requests fails.
	maxReportedErrors = 5
	// How often to log the progress of a batch of requests.
	progressEvery = 1000
)

// Config holds the settings of a Seeder.
type Config struct {
	// The minimum number of active, non-bot users the instance should have.
	TotalUsers int
	// The password set for every user the load-test logs in as.
	Password string
	// The prefix of the username and email of the created users.
	NewUsersPrefix string
	// The number of existing users sampled in each team to decide how many,
	// and which, channels the created users join.
	SampleSize int
	// The maximum number of concurrent requests.
	Concurrency int
}

// IsValid reports whether the configuration is valid.
func (c Config) IsValid() error {
	if c.TotalUsers < 0 {
		return errors.New("userpool: TotalUsers cannot be negative")
	}
	if c.Password == "" || strings.ContainsFunc(c.Password, isSpace) {
		return errors.New("userpool: Password cannot be empty or contain whitespace")
	}
	if !model.IsValidUsername(c.NewUsersPrefix + "-1") {
		return fmt.Errorf("userpool: NewUsersPrefix %q doesn't produce valid usernames", c.NewUsersPrefix)
	}
	if c.SampleSize < 1 {
		return errors.New("userpool: SampleSize must be greater than zero")
	}
	if c.Concurrency < 1 {
		return errors.New("userpool: Concurrency must be greater than zero")
	}
	return nil
}

func isSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// Reasons why a user is excluded from the users the load-test logs in as.
const (
	ExcludedDeactivated = "deactivated"
	ExcludedBot         = "bot"
	ExcludedRemote      = "remote"
	ExcludedExternal    = "external authentication"
	ExcludedMagicLink   = "magic link"
	ExcludedAdmin       = "system admin"
	ExcludedGuest       = "guest"
	ExcludedNoTeam      = "not in a team"
)

// Inventory describes the users and teams of the instance.
type Inventory struct {
	Users []*model.User
	Teams []*model.Team
	// The IDs of the teams each user is a member of, by user ID.
	UserTeams map[string][]string
}

// exclusionReason returns why the load-test can't log in as the user, or an
// empty string if it can.
func (inv *Inventory) exclusionReason(u *model.User) string {
	switch {
	case u.DeleteAt != 0:
		return ExcludedDeactivated
	case u.IsBot:
		return ExcludedBot
	case u.IsRemote():
		return ExcludedRemote
	case u.AuthService != "" && u.AuthService != model.UserAuthServiceEmail:
		// LDAP, SAML and OAuth users have no password.
		return ExcludedExternal
	case u.IsMagicLinkEnabled():
		return ExcludedMagicLink
	case u.IsSystemAdmin():
		// Permission policies apply to roles, so admins would skew the share
		// of users granted access.
		return ExcludedAdmin
	case u.IsGuest():
		return ExcludedGuest
	case len(inv.UserTeams[u.Id]) == 0:
		// The simulated users don't join teams.
		return ExcludedNoTeam
	}
	return ""
}

// isActive reports whether u counts towards Config.TotalUsers, and gets
// attribute values.
func isActive(u *model.User) bool {
	return u.DeleteAt == 0 && !u.IsBot && !u.IsRemote()
}

// ActiveUsers returns the active, non-bot users.
func (inv *Inventory) ActiveUsers() []*model.User {
	var active []*model.User
	for _, u := range inv.Users {
		if isActive(u) {
			active = append(active, u)
		}
	}
	return active
}

// Result describes the users prepared by a Seeder.
type Result struct {
	// The number of active, non-bot users found before creating any.
	ExistingUsers int
	// The users created.
	Created []*model.User
	// The active, non-bot users, including the created ones. These are the
	// users that get attribute values.
	Active []*model.User
	// The users the load-test logs in as, sorted by ID.
	Eligible []*model.User
	// The number of users excluded from Eligible, by reason.
	Excluded map[string]int
}

// Seeder prepares the users of the target instance.
type Seeder struct {
	client *model.Client4
	cfg    Config
}

// New returns a Seeder using the given client, which must be logged in as a
// system admin.
func New(client *model.Client4, cfg Config) (*Seeder, error) {
	if err := cfg.IsValid(); err != nil {
		return nil, err
	}
	return &Seeder{client: client, cfg: cfg}, nil
}

// Run creates the missing users, makes them members of teams and channels,
// and sets the configured password for every user the load-test can log in
// as. It never deletes users.
func (s *Seeder) Run(ctx context.Context) (*Result, error) {
	inv, err := FetchInventory(ctx, s.client)
	if err != nil {
		return nil, err
	}

	res := &Result{Excluded: map[string]int{}, ExistingUsers: len(inv.ActiveUsers())}
	mlog.Info("userpool: found users", mlog.Int("total", len(inv.Users)), mlog.Int("active_non_bot", res.ExistingUsers), mlog.Int("teams", len(inv.Teams)))

	// Decide the channels the created users join before creating them, so
	// that they don't count as members.
	toCreate := max(0, s.cfg.TotalUsers-res.ExistingUsers)
	var plans map[string]*teamPlan
	if toCreate > 0 {
		if len(inv.Teams) == 0 {
			return nil, errors.New("userpool: there are no teams to add the created users to")
		}
		plans, err = s.planMemberships(ctx, inv)
		if err != nil {
			return nil, err
		}
	}

	created, err := s.createUsers(ctx, inv, toCreate)
	if err != nil {
		return nil, err
	}
	res.Created = created

	if len(created) > 0 {
		if err := s.addMemberships(ctx, inv, plans, created); err != nil {
			return nil, err
		}
	}

	createdIDs := make(map[string]bool, len(created))
	for _, u := range created {
		createdIDs[u.Id] = true
	}
	res.Active = inv.ActiveUsers()
	var toReset []*model.User
	for _, u := range inv.Users {
		if reason := inv.exclusionReason(u); reason != "" {
			res.Excluded[reason]++
			continue
		}
		res.Eligible = append(res.Eligible, u)
		if !createdIDs[u.Id] {
			toReset = append(toReset, u)
		}
	}
	slices.SortFunc(res.Eligible, func(a, b *model.User) int { return cmp.Compare(a.Id, b.Id) })

	if err := s.resetPasswords(ctx, toReset); err != nil {
		return nil, err
	}

	return res, nil
}

// FetchInventory lists the users, teams and team memberships of the instance.
func FetchInventory(ctx context.Context, client *model.Client4) (*Inventory, error) {
	inv := &Inventory{UserTeams: map[string][]string{}}

	for page := 0; ; page++ {
		users, _, err := client.GetUsers(ctx, page, perPage, "")
		if err != nil {
			return nil, fmt.Errorf("userpool: failed to get users: %w", err)
		}
		inv.Users = append(inv.Users, users...)
		if len(users) < perPage {
			break
		}
	}

	for page := 0; ; page++ {
		teams, _, err := client.GetAllTeams(ctx, "", page, perPage)
		if err != nil {
			return nil, fmt.Errorf("userpool: failed to get teams: %w", err)
		}
		for _, t := range teams {
			if t.DeleteAt == 0 {
				inv.Teams = append(inv.Teams, t)
			}
		}
		if len(teams) < perPage {
			break
		}
	}
	slices.SortFunc(inv.Teams, func(a, b *model.Team) int { return cmp.Compare(a.Id, b.Id) })

	for _, team := range inv.Teams {
		for page := 0; ; page++ {
			members, _, err := client.GetTeamMembers(ctx, team.Id, page, perPage, "")
			if err != nil {
				return nil, fmt.Errorf("userpool: failed to get members of team %q: %w", team.Name, err)
			}
			for _, m := range members {
				if m.DeleteAt == 0 {
					inv.UserTeams[m.UserId] = append(inv.UserTeams[m.UserId], team.Id)
				}
			}
			if len(members) < perPage {
				break
			}
		}
	}

	return inv, nil
}

// forEach runs fn on every item, running at most concurrency of them at
// once. It returns an error summarizing the failures, if any.
func forEach[T any](ctx context.Context, concurrency int, what string, items []T, fn func(context.Context, T) error) error {
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		errs   []error
		failed int
		done   int
	)
	sem := make(chan struct{}, concurrency)
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() {
				<-sem
				wg.Done()
			}()
			err := fn(ctx, item)

			mu.Lock()
			defer mu.Unlock()
			done++
			if err != nil {
				failed++
				if len(errs) < maxReportedErrors {
					errs = append(errs, err)
				}
			}
			if done%progressEvery == 0 {
				mlog.Info("userpool: progress", mlog.String("task", what), mlog.Int("done", done), mlog.Int("total", len(items)))
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("userpool: failed %s for %d of %d items: %w", what, failed, len(items), errors.Join(errs...))
	}
	return nil
}

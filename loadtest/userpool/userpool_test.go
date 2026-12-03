// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userpool

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeServer implements the subset of the API used by the Seeder.
type fakeServer struct {
	t  *testing.T
	mu sync.Mutex

	users          []*model.User
	teams          []*model.Team
	teamMembers    map[string][]string // team ID -> user IDs
	channels       map[string][]*model.Channel
	channelMembers map[string][]string // channel ID -> user IDs
	passwords      map[string]string   // user ID -> hash
	created        int
}

func newFakeServer(t *testing.T) *fakeServer {
	user := func(id, username string, mods ...func(*model.User)) *model.User {
		u := &model.User{Id: id, Username: username, Email: username + "@test.com", Roles: model.SystemUserRoleId}
		for _, m := range mods {
			m(u)
		}
		return u
	}
	return &fakeServer{
		t: t,
		users: []*model.User{
			user("admin", "sysadmin", func(u *model.User) { u.Roles = model.SystemAdminRoleId + " " + model.SystemUserRoleId }),
			user("bot", "bot", func(u *model.User) { u.IsBot = true }),
			user("gone", "gone", func(u *model.User) { u.DeleteAt = 1 }),
			user("ldap", "ldap", func(u *model.User) { u.AuthService = model.UserAuthServiceLdap }),
			user("guest", "guest", func(u *model.User) { u.Roles = model.SystemGuestRoleId }),
			user("u1", "u1"),
			user("u2", "u2"),
			// Takes the first name of the created users.
			user("u3", "ltuser-1"),
			user("u4", "noteam"),
			user("u5", "u5"),
		},
		teams: []*model.Team{{Id: "team_b", Name: "b"}, {Id: "team_a", Name: "a"}},
		teamMembers: map[string][]string{
			"team_a": {"admin", "bot", "gone", "ldap", "guest", "u1", "u2", "u3"},
			"team_b": {"u5"},
		},
		channels: map[string][]*model.Channel{
			"team_a/public":  {{Id: "a1", Type: model.ChannelTypeOpen}, {Id: "a2", Type: model.ChannelTypeOpen}, {Id: "archived", DeleteAt: 1}},
			"team_a/private": {{Id: "a3", Type: model.ChannelTypePrivate}},
			"team_b/public":  {{Id: "b1", Type: model.ChannelTypeOpen}},
		},
		channelMembers: map[string][]string{
			"a1":       {"u1", "u2", "u3", "guest"},
			"a2":       {"u1", "u2", "guest"},
			"a3":       {"u2", "guest"},
			"archived": {"u3"},
			"dm":       {"u1", "u3"},
			"b1":       {"u5"},
		},
		passwords: map[string]string{},
	}
}

func (s *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := strings.TrimPrefix(r.URL.Path, "/api/v4")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		require.NoError(s.t, json.NewEncoder(w).Encode(v))
	}
	decode := func(v any) {
		require.NoError(s.t, json.NewDecoder(r.Body).Decode(v))
	}
	paginate := func(n int) (int, int) {
		start := min(page*perPage, n)
		return start, min(start+perPage, n)
	}

	switch {
	case r.Method == http.MethodGet && path == "/users":
		start, end := paginate(len(s.users))
		writeJSON(s.users[start:end])
	case r.Method == http.MethodPost && path == "/users":
		var u model.User
		decode(&u)
		assert.Equal(s.t, "secret123", u.Password)
		assert.True(s.t, u.EmailVerified)
		s.created++
		u.Id = "new" + strconv.Itoa(s.created)
		u.Password = ""
		u.Roles = model.SystemUserRoleId
		s.users = append(s.users, &u)
		w.WriteHeader(http.StatusCreated)
		writeJSON(u)
	case r.Method == http.MethodGet && path == "/teams":
		start, end := paginate(len(s.teams))
		writeJSON(s.teams[start:end])
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "teams" && parts[2] == "members":
		var members []*model.TeamMember
		for _, id := range s.teamMembers[parts[1]] {
			members = append(members, &model.TeamMember{TeamId: parts[1], UserId: id})
		}
		start, end := paginate(len(members))
		writeJSON(members[start:end])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "teams" && parts[3] == "batch":
		var members []*model.TeamMember
		decode(&members)
		for _, m := range members {
			s.teamMembers[parts[1]] = append(s.teamMembers[parts[1]], m.UserId)
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(members)
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "teams" && parts[2] == "channels":
		channels := s.channels[parts[1]+"/public"]
		start, end := paginate(len(channels))
		writeJSON(channels[start:end])
	case r.Method == http.MethodGet && len(parts) == 4 && parts[0] == "teams" && parts[3] == "private":
		channels := s.channels[parts[1]+"/private"]
		start, end := paginate(len(channels))
		writeJSON(channels[start:end])
	case r.Method == http.MethodGet && len(parts) == 6 && parts[0] == "users" && parts[5] == "members":
		var members model.ChannelMembers
		for channelID, userIDs := range s.channelMembers {
			if slices.Contains(userIDs, parts[1]) {
				members = append(members, model.ChannelMember{ChannelId: channelID, UserId: parts[1]})
			}
		}
		writeJSON(members)
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "channels" && parts[2] == "members":
		var body struct {
			UserIDs []string `json:"user_ids"`
		}
		decode(&body)
		s.channelMembers[parts[1]] = append(s.channelMembers[parts[1]], body.UserIDs...)
		w.WriteHeader(http.StatusCreated)
		writeJSON([]*model.ChannelMember{})
	case r.Method == http.MethodPut && len(parts) == 3 && parts[0] == "users" && parts[2] == "password":
		var body map[string]string
		decode(&body)
		assert.Equal(s.t, "true", body["already_hashed"])
		s.passwords[parts[1]] = body["new_password"]
		writeJSON(map[string]string{"status": "OK"})
	default:
		s.t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusNotFound)
	}
}

func testConfig() Config {
	return Config{
		Password:       "secret123",
		NewUsersPrefix: "ltuser",
		SampleSize:     10,
		Concurrency:    4,
	}
}

func TestSeeder(t *testing.T) {
	srv := newFakeServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	client := model.NewAPIv4Client(ts.URL)

	cfg := testConfig()
	// 8 active, non-bot users exist: admin, ldap, guest, u1-u5.
	cfg.TotalUsers = 12
	s, err := New(client, cfg)
	require.NoError(t, err)

	res, err := s.Run(context.Background())
	require.NoError(t, err)

	t.Run("missing users are created", func(t *testing.T) {
		assert.Equal(t, 8, res.ExistingUsers)
		var names []string
		for _, u := range res.Created {
			names = append(names, u.Username)
		}
		assert.Equal(t, []string{"ltuser-2", "ltuser-3", "ltuser-4", "ltuser-5"}, names)
		assert.Len(t, res.Active, 12)
	})

	// Users are created concurrently, so their IDs don't follow their names.
	// They're spread among teams sorted by ID in the order of their names.
	require.Len(t, res.Created, 4)
	inA := []string{res.Created[0].Id, res.Created[2].Id}
	inB := []string{res.Created[1].Id, res.Created[3].Id}

	t.Run("created users are spread among teams", func(t *testing.T) {
		assert.ElementsMatch(t, inA, srv.teamMembers["team_a"][8:])
		assert.ElementsMatch(t, inB, srv.teamMembers["team_b"][1:])
	})

	t.Run("created users join as many channels as the sampled users", func(t *testing.T) {
		// u1, u2 and u3 are members of 2, 3 and 1 channels of team_a,
		// ignoring the DM and the archived channel: the median is 2.
		count := func(userID string, channels ...string) int {
			n := 0
			for _, c := range channels {
				for _, id := range srv.channelMembers[c] {
					if id == userID {
						n++
					}
				}
			}
			return n
		}
		for _, id := range inA {
			assert.Equal(t, 2, count(id, "a1", "a2", "a3"), id)
			assert.Zero(t, count(id, "b1", "dm", "archived"), id)
		}
		for _, id := range inB {
			assert.Equal(t, 1, count(id, "b1"), id)
			assert.Zero(t, count(id, "a1", "a2", "a3", "dm", "archived"), id)
		}
	})

	t.Run("only eligible users are logged in as", func(t *testing.T) {
		var ids []string
		for _, u := range res.Eligible {
			ids = append(ids, u.Id)
		}
		assert.Equal(t, []string{"new1", "new2", "new3", "new4", "u1", "u2", "u3", "u5"}, ids, "sorted by ID")
		assert.Equal(t, map[string]int{
			ExcludedAdmin:       1,
			ExcludedBot:         1,
			ExcludedDeactivated: 1,
			ExcludedExternal:    1,
			ExcludedGuest:       1,
			ExcludedNoTeam:      1,
		}, res.Excluded)
	})

	t.Run("passwords of existing eligible users are reset", func(t *testing.T) {
		assert.Len(t, srv.passwords, 4)
		for _, id := range []string{"u1", "u2", "u3", "u5"} {
			assert.True(t, strings.HasPrefix(srv.passwords[id], "$pbkdf2$f=SHA256,w=600000,l=32$"), id)
		}
	})

	t.Run("running again creates no users", func(t *testing.T) {
		res, err := s.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 12, res.ExistingUsers)
		assert.Empty(t, res.Created)
		assert.Len(t, res.Eligible, 8)
		assert.Equal(t, 4, srv.created)
	})

	t.Run("more users than configured are kept", func(t *testing.T) {
		cfg.TotalUsers = 1
		s, err := New(client, cfg)
		require.NoError(t, err)
		res, err := s.Run(context.Background())
		require.NoError(t, err)
		assert.Empty(t, res.Created)
		assert.Len(t, res.Active, 12)
	})
}

func TestConfigIsValid(t *testing.T) {
	require.NoError(t, testConfig().IsValid())

	for name, mod := range map[string]func(*Config){
		"negative total":       func(c *Config) { c.TotalUsers = -1 },
		"empty password":       func(c *Config) { c.Password = "" },
		"password with spaces": func(c *Config) { c.Password = "a b" },
		"invalid prefix":       func(c *Config) { c.NewUsersPrefix = "Not Valid" },
		"zero sample size":     func(c *Config) { c.SampleSize = 0 },
		"zero concurrency":     func(c *Config) { c.Concurrency = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig()
			mod(&cfg)
			require.Error(t, cfg.IsValid())
		})
	}
}

func TestHashPassword(t *testing.T) {
	hash, err := HashPassword("testPass123$")
	require.NoError(t, err)

	parts := strings.Split(hash, "$")
	require.Len(t, parts, 5)
	assert.Equal(t, "pbkdf2", parts[1])
	assert.Equal(t, "f=SHA256,w=600000,l=32", parts[2])

	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	require.NoError(t, err)
	assert.Len(t, salt, 16)
	key, err := pbkdf2.Key(sha256.New, "testPass123$", salt, 600000, 32)
	require.NoError(t, err)
	assert.Equal(t, base64.RawStdEncoding.EncodeToString(key), parts[4])
}

func TestPickChannels(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	popularity := map[string]int{"a": 100, "b": 1, "c": 1, "none": 0}

	t.Run("picks distinct channels with a weight", func(t *testing.T) {
		picked := pickChannels(r, popularity, 10)
		assert.ElementsMatch(t, []string{"a", "b", "c"}, picked)
		assert.Empty(t, pickChannels(r, popularity, 0))
	})

	t.Run("favors popular channels", func(t *testing.T) {
		hits := 0
		for range 1000 {
			if pickChannels(r, popularity, 1)[0] == "a" {
				hits++
			}
		}
		assert.Greater(t, hits, 950)
	})
}

func TestMedian(t *testing.T) {
	assert.Equal(t, 0, median(nil))
	assert.Equal(t, 2, median([]int{3, 1, 2}))
	assert.Equal(t, 3, median([]int{4, 1, 3, 2}))
}

func TestCredentialLines(t *testing.T) {
	lines := CredentialLines([]*model.User{{Email: "A@Example.com"}, {Email: "b@example.com"}}, "pw")
	assert.Equal(t, []string{"a@example.com pw", "b@example.com pw"}, lines)
}

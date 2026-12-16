// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package simulcontroller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user/userentity"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

// postMarksFixture is a user entity backed by a test server that records the
// requests and answers each path with the canned body in responses.
type postMarksFixture struct {
	t         *testing.T
	store     *memstore.MemStore
	ue        *userentity.UserEntity
	self      *model.User
	channel   *model.Channel
	mut       sync.Mutex
	requests  []recordedRequest
	responses map[string]string
}

func newPostMarksFixture(t *testing.T) *postMarksFixture {
	f := &postMarksFixture{t: t, responses: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mut.Lock()
		f.requests = append(f.requests, recordedRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(body)})
		resp, ok := f.responses[r.URL.Path]
		f.mut.Unlock()
		if !ok {
			resp = "[]"
		}
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)

	store, err := memstore.New(nil)
	require.NoError(t, err)
	f.store = store

	f.self = &model.User{Id: model.NewId(), Username: "self"}
	require.NoError(t, store.SetUser(f.self))

	team := &model.Team{Id: model.NewId()}
	require.NoError(t, store.SetTeam(team))
	f.channel = &model.Channel{Id: model.NewId(), TeamId: team.Id, Type: model.ChannelTypeOpen}
	require.NoError(t, store.SetChannel(f.channel))
	require.NoError(t, store.SetCurrentChannel(f.channel))
	require.NoError(t, store.SetChannelMember(f.channel.Id, &model.ChannelMember{
		ChannelId:   f.channel.Id,
		UserId:      f.self.Id,
		NotifyProps: model.StringMap{notifyPropMarkUnread: markUnreadAll},
	}))

	f.ue = userentity.New(userentity.Setup{Store: store}, userentity.Config{
		ServerURL:    srv.URL,
		WebSocketURL: "ws" + strings.TrimPrefix(srv.URL, "http"),
	})
	return f
}

func (f *postMarksFixture) addPost(p *model.Post) *model.Post {
	if p.Id == "" {
		p.Id = model.NewId()
	}
	p.ChannelId = f.channel.Id
	if p.UserId == "" {
		p.UserId = f.self.Id
	}
	require.NoError(f.t, f.store.SetPost(p))
	return p
}

func (f *postMarksFixture) respondJSON(path string, v any) {
	b, err := json.Marshal(v)
	require.NoError(f.t, err)
	f.mut.Lock()
	f.responses[path] = string(b)
	f.mut.Unlock()
}

func (f *postMarksFixture) requestsFor(method, path string) []recordedRequest {
	f.mut.Lock()
	defer f.mut.Unlock()
	var out []recordedRequest
	for _, r := range f.requests {
		if r.Method == method && r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func TestPostMarkActionsAreGatedByConfig(t *testing.T) {
	names := []string{"ViewPinnedPosts", "ViewSavedPosts", "PinPost", "MarkPostUnread", "ToggleChannelMute"}

	t.Run("disabled by default", func(t *testing.T) {
		cfg, err := ReadConfig("")
		require.NoError(t, err)
		require.False(t, cfg.EnablePostMarkActions)

		c := &SimulController{config: cfg}
		for _, a := range getActionList(c) {
			require.NotContains(t, names, a.name)
		}
	})

	t.Run("enabled", func(t *testing.T) {
		off := getActionList(&SimulController{config: &Config{}})
		on := getActionList(&SimulController{config: &Config{EnablePostMarkActions: true}})
		require.Len(t, on, len(off)+len(names))

		var added float64
		for _, a := range on[len(off):] {
			require.Contains(t, names, a.name)
			require.Greater(t, a.frequency, 0.0)
			require.LessOrEqual(t, a.frequency, 0.02)
			added += a.frequency
		}

		// pickAction scales every weight by the smallest non-zero frequency, so
		// the new actions must not lower it or the weights of all the other
		// actions would change.
		minFreq := func(list []userAction) float64 {
			m := 0.0
			for _, a := range list {
				if a.frequency > 0 && (m == 0 || a.frequency < m) {
					m = a.frequency
				}
			}
			return m
		}
		require.InDelta(t, minFreq(off), minFreq(on), 1e-12)

		var total float64
		for _, a := range off {
			total += a.frequency
		}
		require.Less(t, added/(total+added), 0.005, "the new actions must stay a tiny share of all actions")
	})
}

func TestViewPinnedPosts(t *testing.T) {
	f := newPostMarksFixture(t)

	author := model.NewId()
	pinned := &model.Post{Id: model.NewId(), UserId: author, ChannelId: f.channel.Id, IsPinned: true, Message: "hello @someone"}
	f.respondJSON("/api/v4/channels/"+f.channel.Id+"/pinned", &model.PostList{
		Order: []string{pinned.Id},
		Posts: map[string]*model.Post{pinned.Id: pinned},
	})

	resp := viewPinnedPosts(f.ue)
	require.NoError(t, resp.Err)

	require.Len(t, f.requestsFor(http.MethodGet, "/api/v4/channels/"+f.channel.Id+"/pinned"), 1)
	// Unknown author and mentioned user are loaded, the channel is known.
	require.Len(t, f.requestsFor(http.MethodPost, "/api/v4/users/ids"), 1)
	require.Len(t, f.requestsFor(http.MethodPost, "/api/v4/users/usernames"), 1)
	require.Empty(t, f.requestsFor(http.MethodGet, "/api/v4/channels/"+f.channel.Id))

	// The posts must not end up in the store.
	_, err := f.store.Post(pinned.Id)
	require.ErrorIs(t, err, memstore.ErrPostNotFound)
}

func TestViewPinnedPostsNoCurrentChannel(t *testing.T) {
	f := newPostMarksFixture(t)
	store, err := memstore.New(nil)
	require.NoError(t, err)
	require.NoError(t, store.SetUser(f.self))
	ue := userentity.New(userentity.Setup{Store: store}, userentity.Config{ServerURL: "http://127.0.0.1:1", WebSocketURL: "ws://127.0.0.1:1"})

	resp := viewPinnedPosts(ue)
	require.NoError(t, resp.Err)
	require.Contains(t, resp.Info, "not set")
}

func TestViewSavedPosts(t *testing.T) {
	f := newPostMarksFixture(t)

	otherChannel := model.NewId()
	saved := &model.Post{Id: model.NewId(), UserId: f.self.Id, ChannelId: otherChannel, Message: "no mention"}
	f.respondJSON("/api/v4/users/"+f.self.Id+"/posts/flagged", &model.PostList{
		Order: []string{saved.Id},
		Posts: map[string]*model.Post{saved.Id: saved},
	})

	f.respondJSON("/api/v4/channels/"+otherChannel, &model.Channel{Id: otherChannel})

	resp := viewSavedPosts(f.ue)
	require.NoError(t, resp.Err)

	reqs := f.requestsFor(http.MethodGet, "/api/v4/users/"+f.self.Id+"/posts/flagged")
	require.Len(t, reqs, 1)
	require.Equal(t, "page=0&per_page=60", reqs[0].Query)
	// The post is from the current user (no profile fetch) and its channel is unknown.
	require.Empty(t, f.requestsFor(http.MethodPost, "/api/v4/users/ids"))
	require.Len(t, f.requestsFor(http.MethodGet, "/api/v4/channels/"+otherChannel), 1)
}

func TestPinPost(t *testing.T) {
	f := newPostMarksFixture(t)
	post := f.addPost(&model.Post{})

	resp := pinPost(f.ue)
	require.NoError(t, resp.Err)

	require.Len(t, f.requestsFor(http.MethodPost, "/api/v4/posts/"+post.Id+"/pin"), 1)
	stored, err := f.store.Post(post.Id)
	require.NoError(t, err)
	require.True(t, stored.IsPinned)

	// Now the only post is pinned: no request is made.
	resp = pinPost(f.ue)
	require.NoError(t, resp.Err)
	require.Contains(t, resp.Info, "already pinned")
	require.Len(t, f.requestsFor(http.MethodPost, "/api/v4/posts/"+post.Id+"/pin"), 1)
}

func TestMarkPostUnread(t *testing.T) {
	f := newPostMarksFixture(t)
	post := f.addPost(&model.Post{})

	resp := markPostUnread(f.ue)
	require.NoError(t, resp.Err)

	reqs := f.requestsFor(http.MethodPost, "/api/v4/users/"+f.self.Id+"/posts/"+post.Id+"/set_unread")
	require.Len(t, reqs, 1)
	require.JSONEq(t, `{"collapsed_threads_supported":true}`, reqs[0].Body)
}

func TestToggleChannelMute(t *testing.T) {
	f := newPostMarksFixture(t)
	path := "/api/v4/channels/" + f.channel.Id + "/members/" + f.self.Id + "/notify_props"

	resp := toggleChannelMute(f.ue)
	require.NoError(t, resp.Err)
	reqs := f.requestsFor(http.MethodPut, path)
	require.Len(t, reqs, 1)
	// Same body as the webapp: ids plus the changed prop.
	require.JSONEq(t, `{"user_id":"`+f.self.Id+`","channel_id":"`+f.channel.Id+`","mark_unread":"mention"}`, reqs[0].Body)
	member, err := f.store.ChannelMember(f.channel.Id, f.self.Id)
	require.NoError(t, err)
	require.Equal(t, markUnreadMention, member.NotifyProps[notifyPropMarkUnread])

	// The second call unmutes the channel again.
	resp = toggleChannelMute(f.ue)
	require.NoError(t, resp.Err)
	reqs = f.requestsFor(http.MethodPut, path)
	require.Len(t, reqs, 2)
	require.Contains(t, reqs[1].Body, `"mark_unread":"all"`)
	member, err = f.store.ChannelMember(f.channel.Id, f.self.Id)
	require.NoError(t, err)
	require.Equal(t, markUnreadAll, member.NotifyProps[notifyPropMarkUnread])
}

func TestPostMarkActionsReportServerErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"id":"x","message":"forbidden","status_code":403}`))
	}))
	defer srv.Close()

	f := newPostMarksFixture(t)
	f.addPost(&model.Post{})
	ue := userentity.New(userentity.Setup{Store: f.store}, userentity.Config{
		ServerURL:    srv.URL,
		WebSocketURL: "ws" + strings.TrimPrefix(srv.URL, "http"),
	})

	for name, action := range map[string]func() error{
		"pinned": func() error { return viewPinnedPosts(ue).Err },
		"saved":  func() error { return viewSavedPosts(ue).Err },
		"pin":    func() error { return pinPost(ue).Err },
		"unread": func() error { return markPostUnread(ue).Err },
		"mute":   func() error { return toggleChannelMute(ue).Err },
	} {
		require.Error(t, action(), name)
	}
}

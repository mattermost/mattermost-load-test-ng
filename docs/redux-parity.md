# Redux store parity

The in-memory store of a simulated user (`loadtest/store/memstore`) mimics the
state shape, the action types, the reducer semantics and the selector names of
the Mattermost webapp Redux store, so that a webapp feature can be ported to a
load-test action with little translation. This page is the checklist of what is
implemented, the table that links action types to Go code, the intentional
deviations, and a recipe to port a feature.

Abbreviations used below:

- `W` = `webapp/channels/src/packages/mattermost-redux/src`
- `WA` = `webapp/channels/src`
- `memstore` = `loadtest/store/memstore`
- `userentity` = `loadtest/user/userentity`

## Architecture in one page

- `loadtest/store/action.go`: `Action{Type, Data}`. `loadtest/store/action_types.go`:
  the constants. Their values are the webapp strings; Go-only types are prefixed
  `LT_`.
- Every webapp reducer file has one Go file in `memstore` (`users.go`,
  `teams.go`, `channels.go`, ...). It holds the slice state struct (with a
  `reset()`), the reducers, the selectors, and the legacy methods that predate
  the parity work. The first lines of each file cite the webapp reducer and
  selector files it mirrors.
- Reducers are unexported `func (s *MemStore) <name>Locked(...)` and run with
  `s.lock` held. The exported wrapper (`ReceivedPost`, `LeaveChannel`, ...)
  takes the lock and calls the reducer, and has a `// Handles <ACTION_TYPE>.`
  comment. Reducers never call exported methods (the RWMutex is not
  reentrant); `TestNoReentrantLock` enforces it.
- `memstore/dispatch.go` has an explicit, ordered reducer table
  (`buildReducerTable`). Like `combineReducers`, several slices can listen to
  the same action (`LEAVE_CHANNEL`, `RECEIVED_NEW_POST`, `POST_REMOVED`,
  `LOGOUT_SUCCESS`); they run in table order. `Dispatch(a)` and
  `BatchActions(as...)` lock once. The typed wrappers are the hot path (no
  boxing); `Dispatch` is used by the websocket handlers that need several
  reducers or by tests.
- Memory is bounded: the big collections are ring maps (`ringmap.go`) with the
  existing `MaxStored*` caps. Re-setting a key reuses its slot, `remove` never
  shrinks the capacity, and evicting an entry drops the data coupled to it (a
  post takes its reactions, files, thread and order ids with it; a user its CPA
  values and profile image). Small-by-construction collections (teams, my
  members, channels, roles, preferences, categories) are unbounded and
  documented. Collections that the webapp stores but that are derivable
  (`profilesInChannel`, `profilesInTeam`, `threadsInTeam`, unread counts) are
  computed on read.
- `Clear()` is the analogue of `LOGOUT_SUCCESS`: every slice is reset, except
  the carve-outs kept by `retainCurrent()` (current user, current team and
  channel entries, server version, performance report, channel views).
- The websocket layer (`userentity/websocket.go`) is a table
  `event type -> handler`, with handlers named after `WA/actions/websocket_actions.jsx`
  (`handleNewPostEvent`, `handleChannelUpdatedEvent`, ...). Handlers decode only
  the fields they need, do no HTTP, and are no-ops when the target entity is not
  stored.

## Parity checklist

Legend: `[x]` done and covered by tests, `[~]` done with a documented
limitation, `[ ]` not done.

### State shape

- [x] users: profiles (ring, current user pinned), statuses with manual / DND end time / last activity, `currentUserId`, CPA values. Derived: `ProfilesInChannel`, `ProfilesInTeam`. Skipped: `profilesNotIn*`, stats, sessions, audits, tokens
- [x] teams: teams, `currentTeamId`, `myMembers`, `membersInTeam` (separate sets). Skipped: team stats, team unreads
- [x] general: client config, license, server version, feature flags (derived cache)
- [x] roles keyed by name; preferences keyed by `category--name`
- [x] channels: channels, `currentChannelId`, `myMembers` (unbounded, joined channels), `membersInChannel` (ring, other users), `messageCounts`, `stats`
- [x] channel categories (`byId` + `orderByTeam`); channel bookmarks by channel
- [~] posts, reactions (`userId-emoji`), files, custom emojis. `postsInChannel` / `postsInThread` are opt-in (`Config.TrackPostOrder`, default off) and store ids only, as a single block (see deviations)
- [x] threads and thread counts; search result ids and pinned ids; typing (lazy expiry); drafts; scheduled posts

### Semantics

- [x] `update_at` guard for posts (`shouldUpdatePost`) and profiles; soft `POST_DELETED` vs hard `POST_REMOVED`; idempotent reactions
- [x] merge vs replace as in the webapp reducers (`RECEIVED_MY_TEAM_MEMBERS` replaces and drops deleted memberships, `RECEIVED_TEAMS_LIST` merges)
- [x] `LEAVE_CHANNEL` and `LEAVE_TEAM` cascades; `LOGOUT_SUCCESS` equals `Clear()` with carve-outs
- [x] `BATCH_ACTIONS` takes the lock once; several reducers per action through the ordered table
- [~] `DELETE_CHANNEL_SUCCESS` has a constant but no reducer: the load test handles channel deletion through `RECEIVED_CHANNEL_DELETED`

### Naming

- [x] every action constant is in the golden webapp list (`loadtest/store/testdata/webapp_action_types.txt`) or starts with `LT_` (`TestActionTypesGolden`)
- [x] reducers have `// Handles <TYPE>.`; files cite their webapp reducer; selectors use the webapp names without the `get` prefix
- [x] websocket handlers are named after the `websocket_actions` functions
- [~] `BATCH_ACTIONS` is `LT_BATCH_ACTIONS` (the webapp type is not in the action types files)

### Wiring

- [x] `userentity` actions store through the typed reducers (`ReceivedMe`, `ReceivedProfilesList`, `ReceivedStatuses`, `ReceivedTeamsList`, `ReceivedMyTeamMembers`, `LeaveTeam`, `LeaveChannel`, `ReceivedRoles`, `ReceivedCPAValues`, `ReceivedBookmark(s)`, `ReceivedNewPost`, `PostRemoved`, `ReceivedReaction`, `ReactionDeleted`, `ReceivedFilesForPost`, thread counts / follow / read / mark-all through `Dispatch`)
- [x] websocket events for posts, reactions, statuses, user updates, channels, members, categories, bookmarks, threads, preferences, roles, config, license, teams, emojis, drafts and typing are routed to reducers
- [~] `control.CollapsedThreadsEnabled` now delegates to the store selector, but `control` and `simulcontroller` still read `Store().Preferences()` and parse preferences by hand instead of using `PreferenceBool`, `UserIds`, `MyTeams`
- [ ] no controller or config path enables `TrackPostOrder`; `RandomPostForChannel` therefore uses its previous scan unless a caller turns it on

### Non-functional

- [x] re-setting a key never burns a ring slot; deletes never shrink capacity; every collection is bounded or derived (`TestMemoryBounds*`)
- [x] `-race` clean; `TestStoreDeadlock`, `TestNoReentrantLock` (lint over `*Locked` bodies)
- [x] benchmarks against the pre-parity baseline in `docs/bench-baseline.txt`
- [x] legacy API (`SetPost`, `Channel`, `GetUser`, `Preferences`, ...) still available, so `control/**` compiles unchanged
- [x] legacy methods are marked `// Deprecated:` with their typed replacement (kept so call sites do not change); `UserStore` embeds the domain fragments, trimming further is deferred

## Action type to method to webapp reducer

Every row has a typed exported method on `*MemStore` (the "Method" column) and
the same reducer is reachable with `Dispatch(store.Action{Type: ..., Data: ...})`.
The Go constant is `store.<Domain><CamelCase>`; the value is the string shown.
"Also" lists other slices that react to the same action.

### Users (`users.go`, mirrors `W/reducers/entities/users.ts`)

| Action type | Method | Notes |
|---|---|---|
| `RECEIVED_ME` | `ReceivedMe` | |
| `RECEIVED_PROFILE` | `ReceivedProfile` | merge, no-op if equal |
| `RECEIVED_PROFILES_LIST` | `ReceivedProfilesList` | |
| `RECEIVED_STATUSES` | `ReceivedStatuses` | touches only the status, one lock hold |
| `RECEIVED_DND_END_TIMES` | `ReceivedDndEndTimes` | |
| `RECEIVED_STATUSES_IS_MANUAL` | `ReceivedStatusesIsManual` | |
| `RECEIVED_LAST_ACTIVITIES` | `ReceivedLastActivities` | |
| `PROFILE_NO_LONGER_VISIBLE` | `ProfileNoLongerVisible` | |
| `RECEIVED_CPA_VALUES` | `ReceivedCPAValues` | merge |
| `CLEAR_CPA_VALUES` | `ClearCPAValues` | |
| `LOGOUT_SUCCESS` | `Clear` | every slice listens; carve-outs kept |

### Teams (`teams.go`, `W/reducers/entities/teams.ts`)

| Action type | Method |
|---|---|
| `SELECT_TEAM` | `SelectTeam` |
| `RECEIVED_TEAM` | `ReceivedTeam` |
| `RECEIVED_TEAMS_LIST` | `ReceivedTeamsList` (merge) |
| `RECEIVED_TEAM_DELETED` | `ReceivedTeamDeleted` |
| `RECEIVED_TEAM_UNARCHIVED` | `ReceivedTeamUnarchived` |
| `RECEIVED_MY_TEAM_MEMBERS` | `ReceivedMyTeamMembers` (replace, drops deleted) |
| `RECEIVED_MY_TEAM_MEMBER` | `ReceivedMyTeamMember` |
| `RECEIVED_TEAM_MEMBERS`, `RECEIVED_MEMBERS_IN_TEAM` | `ReceivedTeamMembers` |
| `RECEIVED_MEMBER_IN_TEAM` | `ReceivedMemberInTeam` |
| `REMOVE_MEMBER_FROM_TEAM` | `RemoveMemberFromTeam` |
| `LEAVE_TEAM` | `LeaveTeam` (cascades to the channels and threads of the team) |

### General, roles, preferences (`general.go`, `roles.go`, `preferences.go`)

| Action type | Method |
|---|---|
| `CLIENT_CONFIG_RECEIVED` | `ClientConfigReceived` (merge; `SetClientConfig` stays as replace) |
| `CLIENT_LICENSE_RECEIVED` | `ClientLicenseReceived` |
| `RECEIVED_SERVER_VERSION` | `ReceivedServerVersion` |
| `RECEIVED_ROLES` | `ReceivedRoles` (keyed by name) |
| `RECEIVED_ROLE` | `ReceivedRole` |
| `RECEIVED_PREFERENCES` | `ReceivedPreferences` |
| `DELETED_PREFERENCES` | `DeletedPreferences` |

### Channels (`channels.go`, `W/reducers/entities/channels.ts`)

| Action type | Method | Also |
|---|---|---|
| `SELECT_CHANNEL` | `SelectChannel` | |
| `RECEIVED_CHANNEL` | `ReceivedChannel` | |
| `RECEIVED_CHANNELS`, `RECEIVED_CHANNELS_LIST` | `ReceivedChannels` | fills `messageCounts` |
| `RECEIVED_MY_CHANNEL_MEMBER(S)` | `ReceivedMyChannelMember(s)` | |
| `RECEIVED_CHANNEL_MEMBER(S)` | `ReceivedChannelMember(s)` | |
| `CHANNEL_MEMBER_ADDED` | `ChannelMemberAdded` | stats member count |
| `CHANNEL_MEMBER_REMOVED`, `REMOVE_MEMBER_FROM_CHANNEL` | `ChannelMemberRemoved` | stats member count |
| `RECEIVED_CHANNEL_STATS` | `ReceivedChannelStats` | |
| `LEAVE_CHANNEL` | `LeaveChannel` | threads, posts, bookmarks, categories |
| `RECEIVED_CHANNEL_DELETED` | `ReceivedChannelDeleted` | threads |
| `UNARCHIVED_CHANNEL_SUCCESS`, `RECEIVED_CHANNEL_UNARCHIVED` | `ReceivedChannelUnarchived` | |
| `INCREMENT_TOTAL_MSG_COUNT` | `IncrementTotalMsgCount` | |
| `INCREMENT_UNREAD_MSG_COUNT` / `DECREMENT_UNREAD_MSG_COUNT` | `IncrementUnreadMsgCount` / `DecrementUnreadMsgCount` | |
| `INCREMENT_UNREAD_MENTION_COUNT` / `DECREMENT_UNREAD_MENTION_COUNT` | `IncrementUnreadMentionCount` / `DecrementUnreadMentionCount` | |
| `RECEIVED_LAST_VIEWED_AT` | `ReceivedLastViewedAt` | |
| `POST_UNREAD_SUCCESS` | `PostUnreadSuccess` | |
| `LT_MARK_CHANNEL_VIEWED` | `Dispatch` | Go-only |
| `LT_REMOVE_USER_FROM_TEAM_CHANNELS` | `Dispatch` | Go-only |
| `RECEIVED_NEW_POST` | (channels reducer) | bumps `last_post_at` and counts |

### Categories and bookmarks (`categories_bookmarks.go`)

| Action type | Method |
|---|---|
| `RECEIVED_CATEGORIES` | `ReceivedCategories` (merge; `SetCategories` stays as replace) |
| `RECEIVED_CATEGORY` | `ReceivedCategory` |
| `RECEIVED_CATEGORY_ORDER` | `ReceivedCategoryOrder` |
| `CATEGORY_DELETED` | `CategoryDeleted` |
| `RECEIVED_BOOKMARKS` | `ReceivedBookmarks` |
| `RECEIVED_BOOKMARK` | `ReceivedBookmark` |
| `BOOKMARK_DELETED` | `BookmarkDeleted` |

### Posts, reactions, files, emojis (`posts.go`, `reactions.go`, `files_emojis.go`)

| Action type | Method | Also |
|---|---|---|
| `RECEIVED_POST` | `ReceivedPost` | reactions (post metadata), search |
| `RECEIVED_NEW_POST` | `ReceivedNewPost` | channels, threads, reactions |
| `RECEIVED_POSTS` | `ReceivedPosts` | reactions |
| `RECEIVED_POSTS_IN_CHANNEL` | `ReceivedPostsInChannel` | ids, only with `TrackPostOrder` |
| `RECEIVED_POSTS_IN_THREAD` | `ReceivedPostsInThread` | ids, only with `TrackPostOrder` |
| `POST_DELETED` | `PostDeleted` | reactions, files, threads, search |
| `POST_REMOVED` | `PostRemoved` (what `DeletePost` does) | reactions, files, threads, search |
| `POST_PINNED_CHANGED` | `PostPinnedChanged` | |
| `RECEIVED_REACTION` | `ReceivedReaction` | |
| `REACTION_DELETED` | `ReactionDeleted` | |
| `RECEIVED_FILES_FOR_POST` | `ReceivedFilesForPost` | |
| `RECEIVED_CUSTOM_EMOJI` | `ReceivedCustomEmoji` | |
| `RECEIVED_CUSTOM_EMOJIS` | `ReceivedCustomEmojis` | add if absent |

### Threads (`threads.go`, `W/reducers/entities/threads/`)

| Action type | Method |
|---|---|
| `RECEIVED_THREAD` | `ReceivedThread` |
| `RECEIVED_THREADS`, `RECEIVED_UNREAD_THREADS` | `ReceivedThreads` |
| `RECEIVED_THREAD_COUNTS` | `ReceivedThreadCounts` |
| `READ_CHANGED_THREAD` | `ReadChangedThread` |
| `FOLLOW_CHANGED_THREAD` | `FollowChangedThread` |
| `ALL_TEAM_THREADS_READ` | `AllTeamThreadsRead` |
| `DECREMENT_THREAD_COUNTS` | `DecrementThreadCounts` |
| `LT_THREAD_UPDATED_FROM_WS` | `Dispatch` (Go-only, `thread_updated` event) |
| `LT_ALL_CHANNEL_THREADS_READ` | `Dispatch` (Go-only) |

### Drafts, scheduled posts, search, typing

| Action type | Method |
|---|---|
| `UPSERT_USER_DRAFT` / `DELETE_USER_DRAFT` | `UpsertUserDraft` / `DeleteUserDraft` |
| `SCHEDULED_POSTS_RECEIVED` | `ScheduledPostsReceived` |
| `SINGLE_SCHEDULED_POST_RECEIVED`, `SCHEDULED_POST_UPDATED` | `SingleScheduledPostReceived` |
| `SCHEDULED_POST_DELETED` | `ScheduledPostDeleted` |
| `RECEIVED_SEARCH_POSTS` | `ReceivedSearchPosts` (ids, capped) |
| `REMOVE_SEARCH_POSTS` | `RemoveSearchPosts` |
| `RECEIVED_SEARCH_PINNED_POSTS` | `ReceivedSearchPinnedPosts` |
| `TYPING` / `STOPPED_TYPING` | `UserTyping` / `Dispatch` (lazy expiry, capped buckets, no timers) |

### Batch

`BatchActions(as...)` runs several actions under one lock. Dispatching an action
of type `LT_BATCH_ACTIONS` with `[]store.Action` as data does the same.

## Intentional deviations

- No immutability, freezing, `reselect` memoization, thunks or middleware. Selectors take the read lock once and return a copy.
- Bounded rings instead of unbounded maps for posts, users, statuses, other users' channel members, threads and reactions. An entry evicted from a ring is gone; the caller must treat "not stored" as a normal case.
- Entities are stored only when the load test needs them. Posts received through the websocket are stored only for the current channel unless `StoreAllPostsFromWS` is set, to avoid flooding the post ring.
- No metadata stripping: consumers read `post.Metadata` as received.
- No block-based `postsInChannel`: when `TrackPostOrder` is on, only one ordered id list per channel is kept, with a global cap tied to the post ring.
- `profilesInChannel`, `profilesInTeam`, `threadsInTeam` and unread counts are derived on read instead of stored.
- `Random*` selectors and the `PerformanceReport` and channel view state are Go-only layers.
- The current user is pinned in `profiles` through `s.user`.
- Admin, integrations, groups, apps, cloud, plugins, jobs and schemes slices are not implemented, nor are request / success / failure thunk bookkeeping action types.
- Legacy methods keep their old not-found sentinels (`Channel()` returns `nil, nil`, `Post()` returns an error, `GetUser()` returns the zero value); new selectors return `(T, bool)`.

## Honest parity estimate

- Over all 565 constants in `W/action_types` (including admin, cloud, integrations, groups, apps, plugins, jobs, schemes and request bookkeeping): about 20 percent. This number is low by design and is not the goal.
- Over the state-bearing actions of the 16 slices a load-test client reads or writes: roughly 70 percent of the actions, 65 percent of the state shape and 75 percent of the merge / replace / cascade semantics of the ones implemented.
- Weighted by how often a webapp client feature needs it (shape, names, semantics and websocket handler naming of what the load test uses): about 60 to 65 percent.

## How to port a webapp feature

1. Find the webapp action type the feature dispatches (in the thunk under `W/actions/` or `WA/actions/`). Search `loadtest/store/testdata/webapp_action_types.txt` for it. If it is not there, it is a Go-only concept: name it `LT_<NAME>`.
2. Look for a constant in `loadtest/store/action_types.go`. If it is missing, add it with the webapp string as value (the golden test fails otherwise, and its message names `scripts/gen_webapp_action_types.sh`, which regenerates the golden list when the webapp changes).
3. Find the reducer in the webapp (`W/reducers/entities/<slice>.ts`) and read what it does to the state: merge or replace, guards, cascades to other slices. In Go, open the matching slice file in `memstore`, add the `<name>Locked` reducer (caller holds the lock; never call exported methods from it) and register it in that file's `<slice>Reducers()` map. If another slice also reacts to this action, register a reducer there too.
4. Add the exported `Received*` style wrapper with `// Handles <ACTION_TYPE>.` that locks and calls the reducer. If it needs a payload, add a struct to `loadtest/store/payloads_*.go` and pass a pointer. Add the method to the interface fragment `loadtest/store/store_<domain>.go` only if code outside `memstore` calls it.
5. Add selectors named after the webapp selector (`get` dropped, exported). Compose them through unexported `*Locked` helpers. New selectors return `(T, bool)`.
6. If the state grows with traffic, bound it: use a `ringMap`, or derive the value on read. Add the slice to `TestMemoryBounds`.
7. Test it: `TestReducer_<ACTION_TYPE>` table tests that mirror the webapp reducer tests (merge vs replace, idempotency, `update_at` guard, cascades).
8. In `userentity`, call the new method from the action that does the HTTP request (`actions_<domain>.go`), and, if the event also arrives over the websocket, add a handler named after the `websocket_actions` function in the matching `ws_*.go` file and register it in `wsEventHandlers` in `websocket.go`. Handlers decode only what they need, do no HTTP, and do nothing when the entity is not stored.
9. Run `go test ./loadtest/store/... ./loadtest/user/...` and `go test -race ./loadtest/store/...`, and compare `go test -bench . -benchmem ./loadtest/store/memstore` against `docs/bench-baseline.txt`.

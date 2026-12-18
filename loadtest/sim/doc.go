// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

// Package sim is the registry of the actions that a simulated user can
// perform, and of the weights that decide how often each one is picked.
//
// An action has a prefixed name ("core:CreatePost", "playbooks:OpenRHS") and a
// Run function; it carries no weight. The weight is given when the action is
// registered, so there is no action without one, and can be replaced later with
// [OverrideWeights].
//
// Actions are registered, usually from an init function, with [Register], one
// call per action. Core actions and actions coming from plugins are registered
// the same way: the only difference between them is the prefix. The registry
// can be inspected with [Actions] and [LookupAction], which return the actions
// along with their weights.
//
// It has no dependency on the rest of the load-test tool, so the controllers
// and the plugins can both import it.
package sim

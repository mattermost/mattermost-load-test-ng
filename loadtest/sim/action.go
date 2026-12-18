// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package sim

import (
	"context"
	"fmt"
	"strings"

	"github.com/blang/semver"
)

// PrefixSeparator separates the prefix of an action's name from the rest of it.
const PrefixSeparator = ":"

// User is the simulated user an [Action] runs for. The registry does not make
// any assumption about it, so the code registering and running the actions
// decides what the concrete type is.
type User any

// Result is the outcome of running an [Action].
type Result struct {
	// Info is an optional message describing what the action has done.
	Info string
	// Err is the error that made the action fail, if any.
	Err error
}

// Action is something a simulated user can do.
type Action struct {
	// Name uniquely identifies the action. It is made of a prefix identifying
	// the owner of the action ("core", "playbooks"...), followed by a colon and a
	// name that is unique among the actions with that prefix, such as
	// "core:CreatePost". Names are public configuration: do not rename an
	// action without keeping an alias for the old name.
	Name string
	// MinServerVersion is the oldest server version the action works with.
	MinServerVersion semver.Version
	// Run performs the action for the given user.
	Run func(ctx context.Context, u User) Result
}

// Prefix returns the part of the action's name before the first colon.
func (a Action) Prefix() string {
	return PrefixOf(a.Name)
}

// Supports returns whether the action can run against a server with the given
// version.
func (a Action) Supports(serverVersion semver.Version) bool {
	return a.MinServerVersion.LTE(serverVersion)
}

// PrefixOf returns the part of name before the first colon, or an empty string if
// name has no prefix.
func PrefixOf(name string) string {
	prefix, _, ok := strings.Cut(name, PrefixSeparator)
	if !ok {
		return ""
	}
	return prefix
}

// Validate checks that the action is well-formed: it has a prefixed name made
// of valid characters, a Run function and a MinServerVersion. [Register]
// panics if the action is not valid.
func (a Action) Validate() error {
	prefix, rest, ok := strings.Cut(a.Name, PrefixSeparator)
	if !ok || prefix == "" || rest == "" {
		return fmt.Errorf("action name %q must have the form <prefix>%s<name>", a.Name, PrefixSeparator)
	}
	if strings.ContainsAny(a.Name, "*, \t\n") {
		return fmt.Errorf("action name %q contains invalid characters", a.Name)
	}
	if a.Run == nil {
		return fmt.Errorf("action %q has no Run function", a.Name)
	}
	if a.MinServerVersion.EQ(semver.Version{}) {
		return fmt.Errorf("action %q must set MinServerVersion", a.Name)
	}
	return nil
}

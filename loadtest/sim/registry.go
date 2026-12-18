// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package sim

import (
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Registry holds registered actions and their weights. Most code uses the package
// level functions, which work on a shared registry; a separate one can be
// created with [NewRegistry], e.g. to isolate tests.
//
// A Registry is safe for concurrent use.
type Registry struct {
	mu sync.RWMutex

	// actions holds the registered actions, with their weights, by name.
	actions map[string]WeightedAction
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{actions: map[string]WeightedAction{}}
}

var defaultRegistry = NewRegistry()

// Register adds the action to the registry, with the weight it is picked with:
// how often it is picked relative to the other actions. A weight of 0 turns the
// action off. It panics if the action is malformed, if the weight is not valid
// or if the name of the action is already registered, as those are programming
// errors that should be caught as soon as the program starts.
func (r *Registry) Register(a Action, w Weight) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := a.Validate(); err != nil {
		panic(fmt.Sprintf("sim: cannot register action: %s", err))
	}
	if err := w.Validate(); err != nil {
		panic(fmt.Sprintf("sim: cannot register action %q: %s", a.Name, err))
	}
	if _, ok := r.actions[a.Name]; ok {
		panic(fmt.Sprintf("sim: action %q is already registered", a.Name))
	}
	r.actions[a.Name] = WeightedAction{Action: a, Weight: w}
}

// OverrideWeights replaces the weight of the given actions. It is meant for the
// code that deploys the actions, not for the code that owns them, and it has to
// run after the actions are registered: a weight for an action that is not
// registered is ignored. A weight of 0 turns the action off. If an action is
// overridden more than once, the last weight stays.
//
// It returns an error, and changes nothing, if any of the weights is not valid.
func (r *Registry) OverrideWeights(weights map[string]Weight) error {
	for name, w := range weights {
		if err := w.Validate(); err != nil {
			return fmt.Errorf("cannot override the weight of %q: %w", name, err)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for name, w := range weights {
		if wa, ok := r.actions[name]; ok {
			wa.Weight = w
			r.actions[name] = wa
		}
	}
	return nil
}

// LookupAction returns the registered action with the given name, along with
// its weight.
func (r *Registry) LookupAction(name string) (WeightedAction, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	wa, ok := r.actions[name]
	return wa, ok
}

// Actions returns all the registered actions along with their weights, sorted
// by name.
func (r *Registry) Actions() []WeightedAction {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := slices.Sorted(maps.Keys(r.actions))
	actions := make([]WeightedAction, 0, len(names))
	for _, name := range names {
		actions = append(actions, r.actions[name])
	}
	return actions
}

// Prefixes returns the distinct prefixes of the registered actions, sorted.
func (r *Registry) Prefixes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	seen := map[string]bool{}
	for _, wa := range r.actions {
		seen[wa.Prefix()] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// Register adds the action to the shared registry. See [Registry.Register].
func Register(a Action, w Weight) {
	defaultRegistry.Register(a, w)
}

// OverrideWeights replaces the weights of actions in the shared registry. See
// [Registry.OverrideWeights].
func OverrideWeights(weights map[string]Weight) error {
	return defaultRegistry.OverrideWeights(weights)
}

// LookupAction returns the action registered with the given name in the shared
// registry.
func LookupAction(name string) (WeightedAction, bool) {
	return defaultRegistry.LookupAction(name)
}

// Actions returns all the actions in the shared registry along with their
// weights, sorted by name.
func Actions() []WeightedAction {
	return defaultRegistry.Actions()
}

// Prefixes returns the distinct action prefixes in the shared registry.
func Prefixes() []string {
	return defaultRegistry.Prefixes()
}

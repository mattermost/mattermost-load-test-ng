// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package sim

import (
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"sort"
	"strings"

	"github.com/blang/semver"
)

// wildcard matches every action, or every action with a prefix when it follows
// "<prefix>:".
const wildcard = "*"

// EnabledWeight is the weight an action that is off takes when [Selection.Enable]
// turns it on and [Selection.Weights] does not give it another one.
const EnabledWeight Weight = 1

// Selection says which of the registered actions are run and how often. All
// the fields are optional, and an empty selection means the registered weights.
//
// The names in the fields are either the exact name of an action
// ("core:CreatePost"), a prefix that selects all the actions of an owner
// ("playbooks:*") or "*", which selects every action.
type Selection struct {
	// Only is an allowlist: if it is not empty, the actions it does not match
	// are off.
	Only []string
	// Enable turns on the actions that are off: the ones that are registered
	// with a weight of 0, and the ones Only left out. They take the weight they
	// were registered with, or [EnabledWeight] if that is 0.
	Enable []string
	// Disable turns the actions off.
	Disable []string
	// Weights sets the weight of the actions. It is applied last, so it wins
	// over the rest: an action with a weight is on, unless the weight is 0. If
	// several names match an action, the exact name wins over a prefix, and the
	// longest prefix wins over a shorter one.
	Weights map[string]float64
}

// IsEmpty returns whether the selection does not select anything.
func (s Selection) IsEmpty() bool {
	return len(s.Only) == 0 && len(s.Enable) == 0 && len(s.Disable) == 0 && len(s.Weights) == 0
}

// Weights is the outcome of applying a [Selection] to the registered actions
// for a given server version: the actions that can be picked and the weight
// of each. It is read-only, so it can be shared by all the simulated users.
type Weights struct {
	// actions are the actions with a weight greater than 0, sorted by name.
	actions []WeightedAction
	// cumulative[i] is the sum of the weights of actions[:i+1].
	cumulative []float64
}

// NewWeights resolves the selection against the actions in the shared
// registry. See [Registry.NewWeights].
func NewWeights(sel Selection, serverVersion semver.Version) (*Weights, error) {
	return defaultRegistry.NewWeights(sel, serverVersion)
}

// NewWeights resolves the selection against the registered actions and the
// given server version, and returns the weights to pick actions with.
//
// The weights start from the registered ones, and then Only, Enable, Disable
// and Weights are applied, in that order. Actions that need a newer server
// than serverVersion are left out.
//
// It returns an error, naming the field of the selection that has the problem,
// if a name does not match any registered action, if a weight is not valid or
// if no action is left to pick.
func (r *Registry) NewWeights(sel Selection, serverVersion semver.Version) (*Weights, error) {
	registered := r.Actions()

	for _, f := range []struct {
		field string
		names []string
	}{
		{"Only", sel.Only},
		{"Enable", sel.Enable},
		{"Disable", sel.Disable},
		{"Weights", mapKeys(sel.Weights)},
	} {
		if err := checkNames(f.field, f.names, registered); err != nil {
			return nil, err
		}
	}
	for _, name := range mapKeys(sel.Weights) {
		if err := Weight(sel.Weights[name]).Validate(); err != nil {
			return nil, fmt.Errorf("invalid Weights: %q: %w", name, err)
		}
	}

	type state struct {
		weight Weight
		// excluded is whether Only left the action out.
		excluded bool
	}
	states := make(map[string]*state, len(registered))
	for _, wa := range registered {
		states[wa.Name] = &state{weight: wa.Weight}
	}

	if len(sel.Only) > 0 {
		for _, wa := range registered {
			if !matchesAny(sel.Only, wa.Name) {
				states[wa.Name].excluded = true
			}
		}
	}

	for _, wa := range registered {
		s := states[wa.Name]
		if matchesAny(sel.Enable, wa.Name) && (s.excluded || s.weight == 0) {
			s.excluded = false
			s.weight = wa.Weight
			if s.weight == 0 {
				s.weight = EnabledWeight
			}
		}
		if matchesAny(sel.Disable, wa.Name) {
			s.weight = 0
		}
		if w, ok := bestWeight(sel.Weights, wa.Name); ok {
			s.excluded = false
			s.weight = Weight(w)
		}
	}

	w := &Weights{}
	var total float64
	for _, wa := range registered {
		s := states[wa.Name]
		if s.excluded || s.weight == 0 || !wa.Supports(serverVersion) {
			continue
		}
		wa.Weight = s.weight
		total += float64(s.weight)
		w.actions = append(w.actions, wa)
		w.cumulative = append(w.cumulative, total)
	}
	if len(w.actions) == 0 {
		return nil, errors.New("the selection leaves no action to pick")
	}
	return w, nil
}

// Actions returns the actions that can be picked, with their weights, sorted
// by name.
func (w *Weights) Actions() []WeightedAction {
	return slices.Clone(w.actions)
}

// Total returns the sum of the weights of the actions that can be picked.
func (w *Weights) Total() float64 {
	return w.cumulative[len(w.cumulative)-1]
}

// Share returns the percentage of the picks that go to each action that can be
// picked, by name.
func (w *Weights) Share() map[string]float64 {
	share := make(map[string]float64, len(w.actions))
	for _, wa := range w.actions {
		share[wa.Name] = 100 * float64(wa.Weight) / w.Total()
	}
	return share
}

// Pick returns a random action, with a probability proportional to its weight.
func (w *Weights) Pick() Action {
	return w.pickAt(rand.Float64())
}

// pickAt returns the action that the given point of the interval [0, 1) falls
// in, when the actions share the interval in proportion to their weights.
func (w *Weights) pickAt(point float64) Action {
	target := point * w.Total()
	i := sort.Search(len(w.cumulative), func(i int) bool { return w.cumulative[i] > target })
	// Rounding can only take the search to the end for a point that is 1 or
	// more.
	i = min(i, len(w.actions)-1)
	return w.actions[i].Action
}

// MatchName returns whether the name of an action matches a name from a
// [Selection]: an exact name, a prefix ("playbooks:*") or "*".
func MatchName(pattern, name string) bool {
	switch {
	case pattern == wildcard:
		return true
	case strings.HasSuffix(pattern, PrefixSeparator+wildcard):
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, wildcard))
	default:
		return pattern == name
	}
}

// checkNames checks that the names are well formed and match some action.
func checkNames(field string, names []string, registered []WeightedAction) error {
	for _, name := range names {
		if strings.Contains(strings.TrimSuffix(name, wildcard), wildcard) ||
			(strings.HasSuffix(name, wildcard) && name != wildcard && !strings.HasSuffix(name, PrefixSeparator+wildcard)) {
			return fmt.Errorf("invalid %s: %q is not a valid name: use an exact name, a prefix such as \"core%s*\" or \"*\"", field, name, PrefixSeparator)
		}
		if !slices.ContainsFunc(registered, func(wa WeightedAction) bool { return MatchName(name, wa.Name) }) {
			if strings.HasSuffix(name, wildcard) {
				return fmt.Errorf("invalid %s: %q does not match any action", field, name)
			}
			return fmt.Errorf("invalid %s: unknown action %q", field, name)
		}
	}
	return nil
}

func matchesAny(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return MatchName(p, name) })
}

// bestWeight returns the weight that applies to the action in a map from names
// of a [Selection] to weights, if any: the exact name wins, then the longest
// prefix, then "*".
func bestWeight(weights map[string]float64, name string) (float64, bool) {
	if w, ok := weights[name]; ok {
		return w, true
	}
	best, bestLen, found := 0.0, -1, false
	for pattern, w := range weights {
		if pattern != name && MatchName(pattern, name) && len(pattern) > bestLen {
			best, bestLen, found = w, len(pattern), true
		}
	}
	return best, found
}

func mapKeys(m map[string]float64) []string {
	return slices.Sorted(maps.Keys(m))
}

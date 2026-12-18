// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package sim

import (
	"fmt"
	"math"
)

// Weight is how often an action is picked relative to the others. A weight of
// 0 turns the action off.
type Weight float64

// Validate checks that the weight is a finite, non-negative number.
func (w Weight) Validate() error {
	if math.IsNaN(float64(w)) || math.IsInf(float64(w), 0) || w < 0 {
		return fmt.Errorf("invalid weight %v", float64(w))
	}
	return nil
}

// WeightedAction is an action along with the weight it is picked with.
type WeightedAction struct {
	Action
	// Weight is the relative frequency with which the action is picked.
	Weight Weight
}

// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

type rmVal struct {
	N int
	S string
}

func newTestRing(t testing.TB, size int) *ringMap[string, rmVal] {
	r, err := newRingMap[string, rmVal](size)
	require.NoError(t, err)
	return r
}

func TestRingMapNewInvalidSize(t *testing.T) {
	_, err := newRingMap[string, rmVal](0)
	require.Error(t, err)
}

func TestRingMapUpsertCopiesValue(t *testing.T) {
	r := newTestRing(t, 3)
	v := &rmVal{N: 1}
	r.upsert("a", v)
	v.N = 2
	got, ok := r.get("a")
	require.True(t, ok)
	require.Equal(t, 1, got.N)
	require.NotSame(t, v, got)
}

func TestRingMapReUpsertNeverEvicts(t *testing.T) {
	r := newTestRing(t, 3)
	for _, k := range []string{"a", "b", "c"} {
		_, _, did := r.upsert(k, &rmVal{})
		require.False(t, did)
	}
	for i := 0; i < 10; i++ {
		for _, k := range []string{"a", "b", "c"} {
			_, ev, did := r.upsert(k, &rmVal{N: i})
			require.False(t, did)
			require.Nil(t, ev)
		}
	}
	require.Equal(t, 3, r.len())
	for _, k := range []string{"a", "b", "c"} {
		got, ok := r.get(k)
		require.True(t, ok)
		require.Equal(t, 9, got.N)
	}
}

func TestRingMapBounded(t *testing.T) {
	const size = 5
	r := newTestRing(t, size)
	for i := 0; i < 3*size; i++ {
		r.upsert(strconv.Itoa(i%7), &rmVal{N: i}) // repeated keys
		require.LessOrEqual(t, r.len(), size)
	}
	for i := 0; i < 3*size; i++ {
		r.upsert(strconv.Itoa(i), &rmVal{N: i})
		require.LessOrEqual(t, r.len(), size)
	}
	require.Equal(t, size, r.len())
}

func TestRingMapEvictionReturned(t *testing.T) {
	r := newTestRing(t, 2)
	r.upsert("a", &rmVal{N: 1})
	r.upsert("b", &rmVal{N: 2})
	k, ev, did := r.upsert("c", &rmVal{N: 3})
	require.True(t, did)
	require.Equal(t, "a", k)
	require.Equal(t, 1, ev.N)
	_, ok := r.get("a")
	require.False(t, ok)
	got, ok := r.get("c")
	require.True(t, ok)
	require.Equal(t, 3, got.N)
	require.Equal(t, 2, r.len())
}

func TestRingMapRemoveKeepsCapacity(t *testing.T) {
	r := newTestRing(t, 3)
	for _, k := range []string{"a", "b", "c"} {
		r.upsert(k, &rmVal{N: 1})
	}
	r.remove("b")
	r.remove("missing")
	require.Equal(t, 2, r.len())
	_, ok := r.get("b")
	require.False(t, ok)

	// Inserting into the freed slot must not evict anything.
	_, _, did := r.upsert("d", &rmVal{N: 4})
	require.False(t, did)
	require.Equal(t, 3, r.len())
	for _, k := range []string{"a", "c", "d"} {
		_, ok := r.get(k)
		require.True(t, ok, k)
	}

	// Removing everything and refilling never exceeds capacity.
	r.remove("a")
	r.remove("c")
	r.remove("d")
	require.Equal(t, 0, r.len())
	for i := 0; i < 10; i++ {
		r.upsert(strconv.Itoa(i), &rmVal{N: i})
		require.LessOrEqual(t, r.len(), 3)
	}
	require.Equal(t, 3, r.len())
}

func TestRingMapRemoveThenRingAdvance(t *testing.T) {
	r := newTestRing(t, 2)
	r.upsert("a", &rmVal{N: 1})
	r.upsert("b", &rmVal{N: 2})
	r.remove("a")
	r.upsert("c", &rmVal{N: 3}) // takes a's freed slot
	// The ring advances to slot 0, which now holds "c".
	k, _, did := r.upsert("d", &rmVal{N: 4})
	require.True(t, did)
	require.Equal(t, "c", k)
	got, ok := r.get("b")
	require.True(t, ok)
	require.Equal(t, 2, got.N)
}

func TestRingMapEach(t *testing.T) {
	r := newTestRing(t, 4)
	for i := 0; i < 4; i++ {
		r.upsert(strconv.Itoa(i), &rmVal{N: i})
	}
	seen := map[string]int{}
	r.each(func(k string, v *rmVal) bool {
		seen[k] = v.N
		return true
	})
	require.Len(t, seen, 4)
	count := 0
	r.each(func(string, *rmVal) bool {
		count++
		return false
	})
	require.Equal(t, 1, count)
}

func TestRingMapReset(t *testing.T) {
	r := newTestRing(t, 3)
	for i := 0; i < 5; i++ {
		r.upsert(strconv.Itoa(i), &rmVal{N: i})
	}
	r.remove("4")
	r.reset()
	require.Equal(t, 0, r.len())
	for i := 0; i < 3; i++ {
		_, _, did := r.upsert(strconv.Itoa(i), &rmVal{N: i})
		require.False(t, did)
	}
	require.Equal(t, 3, r.len())
}

func BenchmarkRingMapUpsertSteadyState(b *testing.B) {
	const size = 1000
	r := newTestRing(b, size)
	keys := make([]string, 4*size)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	v := &rmVal{N: 1, S: "x"}
	for i := 0; i < 2*size; i++ { // warm up: fill the ring and map buckets
		r.upsert(keys[i], v)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.upsert(keys[i%len(keys)], v)
	}
}

type rmPtrVal struct {
	P *rmVal
}

func newPtrRing(t testing.TB, size int) *ringMap[string, rmPtrVal] {
	r, err := newRingMap[string, rmPtrVal](size)
	require.NoError(t, err)
	// Like cloneThreadResponse: copy through the pointer, overwriting it in place.
	r.copyFn = func(dst, src *rmPtrVal) {
		if src.P == nil {
			dst.P = nil
			return
		}
		if dst.P == nil {
			dst.P = &rmVal{}
		}
		*dst.P = *src.P
	}
	return r
}

func TestRingMapEvictedIsIndependentOfSlot(t *testing.T) {
	r := newPtrRing(t, 2)
	r.upsert("a", &rmPtrVal{P: &rmVal{N: 1}})
	r.upsert("b", &rmPtrVal{P: &rmVal{N: 2}})

	k, ev, did := r.upsert("c", &rmPtrVal{P: &rmVal{N: 3}})
	require.True(t, did)
	require.Equal(t, "a", k)
	require.NotNil(t, ev.P)
	require.Equal(t, 1, ev.P.N, "evicted value must not show the new value")
	got, ok := r.get("c")
	require.True(t, ok)
	require.Equal(t, 3, got.P.N)
	require.NotSame(t, got.P, ev.P)

	// A new value without a pointer must not inherit the evicted one's.
	_, _, did = r.upsert("d", &rmPtrVal{})
	require.True(t, did)
	got, ok = r.get("d")
	require.True(t, ok)
	require.Nil(t, got.P)
}

// The eviction order is only approximately FIFO after removals: a freed slot
// keeps its place in the queue.
func TestRingMapEvictsSlotAtCursorAfterRemove(t *testing.T) {
	r := newTestRing(t, 3)
	for _, k := range []string{"a", "b", "c"} {
		r.upsert(k, &rmVal{})
	}
	r.remove("b")
	_, _, did := r.upsert("d", &rmVal{}) // takes b's slot, no eviction
	require.False(t, did)
	k, _, did := r.upsert("e", &rmVal{})
	require.True(t, did)
	require.Equal(t, "a", k)
	k, _, did = r.upsert("f", &rmVal{})
	require.True(t, did)
	require.Equal(t, "d", k) // documented: d sits at the cursor although c is older
	require.Equal(t, 3, r.len())
}

// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// ringMap is a bounded map whose values live in the pooled slots of a CQueue.
// When it is full, inserting a new key evicts the slot at the queue cursor,
// which is the oldest slot as long as nothing was removed. Re-inserting an
// existing key reuses its slot and never evicts anything. Removing a key frees
// its slot, which is reused by the next insert, so capacity never shrinks. A
// reused slot keeps its original position in the queue, so after removals the
// eviction order is only approximately FIFO: callers must not rely on it.
//
// It is not safe for concurrent use: callers hold the store lock.
type ringMap[K comparable, V any] struct {
	queue   *CQueue[V]
	slots   []*V              // slot pointers by position, as handed out by queue.Get().
	keys    []K               // key held by each slot, valid only where used is true.
	used    []bool            // whether each slot currently holds a live entry.
	index   map[K]int         // key -> slot position.
	free    []int             // positions of freed slots, consumed before advancing the queue.
	next    int               // position the next queue.Get() will return, mirrors the queue.
	size    int               // capacity.
	scratch V                 // copy of the last evicted value, see upsert.
	zeroVal V                 // zero value used to clear freed slots.
	copyFn  func(dst, src *V) // how values are copied into slots; nil means a plain struct copy.
}

// newRingMap creates a ringMap holding at most size entries.
func newRingMap[K comparable, V any](size int) (*ringMap[K, V], error) {
	q, err := NewCQueue[V](size)
	if err != nil {
		return nil, err
	}
	return &ringMap[K, V]{
		queue: q,
		slots: make([]*V, 0, size),
		keys:  make([]K, 0, size),
		used:  make([]bool, 0, size),
		index: make(map[K]int, size),
		size:  size,
	}, nil
}

// upsert copies v into the slot of key k, taking a new slot if k is absent. If
// that requires overwriting a live entry, its key and a copy of its value are
// returned. The evicted pointer is only valid until the next call to upsert.
func (r *ringMap[K, V]) upsert(k K, v *V) (evictedKey K, evicted *V, didEvict bool) {
	if pos, ok := r.index[k]; ok {
		r.assign(r.slots[pos], v)
		return evictedKey, nil, false
	}

	var pos int
	if n := len(r.free); n > 0 {
		pos = r.free[n-1]
		r.free = r.free[:n-1]
	} else {
		pos = r.next
		slot := r.queue.Get()
		r.next++
		if r.next == r.size {
			r.next = 0
		}
		if pos == len(r.slots) {
			r.slots = append(r.slots, slot)
			r.keys = append(r.keys, k)
			r.used = append(r.used, false)
		}
		if r.used[pos] {
			// Delete the old key only if it still maps to this slot.
			if old := r.keys[pos]; r.index[old] == pos {
				delete(r.index, old)
				evictedKey = old
				r.snapshot(r.slots[pos])
				evicted = &r.scratch
				didEvict = true
			}
		}
	}

	r.assign(r.slots[pos], v)
	r.keys[pos] = k
	r.used[pos] = true
	r.index[k] = pos
	return evictedKey, evicted, didEvict
}

// snapshot copies the value of a slot into r.scratch through the same path as
// assign, so the snapshot shares no pointers with the slot, which is about to
// be overwritten.
func (r *ringMap[K, V]) snapshot(src *V) {
	r.assign(&r.scratch, src)
}

// assign copies src into the slot dst.
func (r *ringMap[K, V]) assign(dst, src *V) {
	if r.copyFn != nil {
		r.copyFn(dst, src)
		return
	}
	*dst = *src
}

// get returns the stored value for k. The pointer is owned by the ringMap.
func (r *ringMap[K, V]) get(k K) (*V, bool) {
	pos, ok := r.index[k]
	if !ok {
		return nil, false
	}
	return r.slots[pos], true
}

// remove deletes k and frees its slot for reuse.
func (r *ringMap[K, V]) remove(k K) {
	pos, ok := r.index[k]
	if !ok {
		return
	}
	delete(r.index, k)
	r.used[pos] = false
	*r.slots[pos] = r.zeroVal
	r.free = append(r.free, pos)
}

// len returns the number of live entries.
func (r *ringMap[K, V]) len() int {
	return len(r.index)
}

// each calls fn for every entry, in slot order, until it returns false. fn must
// not modify the ringMap. The order is deterministic (unlike iterating a Go
// map), so callers that take the first N entries are biased towards the oldest
// slots; callers needing randomness must pick at random themselves.
func (r *ringMap[K, V]) each(fn func(K, *V) bool) {
	for pos, used := range r.used {
		if used && !fn(r.keys[pos], r.slots[pos]) {
			return
		}
	}
}

// reset removes all entries, keeping the allocated slots for reuse.
func (r *ringMap[K, V]) reset() {
	clear(r.index)
	for i := range r.slots {
		*r.slots[i] = r.zeroVal
		r.used[i] = false
	}
	r.free = r.free[:0]
	r.next = 0
	r.queue.Reset()
}

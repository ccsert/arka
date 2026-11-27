package postgres

import "sync"

// Coalesce callers already waiting behind a write to the same key. The first
// caller executes immediately, with no timer, background worker or deferred flush.
type writeGroups[K comparable, T any] struct {
	mu   sync.Mutex
	tail map[K]*writeGroup[T]
}

type writeGroup[T any] struct {
	items   []T
	done    chan struct{}
	started bool
}

func (g *writeGroups[K, T]) run(key K, item T, flush func([]T)) {
	g.mu.Lock()
	if g.tail == nil {
		g.tail = make(map[K]*writeGroup[T])
	}
	prev := g.tail[key]
	if prev != nil && !prev.started && len(prev.items) < 128 {
		prev.items = append(prev.items, item)
		g.mu.Unlock()
		<-prev.done
		return
	}
	group := &writeGroup[T]{items: []T{item}, done: make(chan struct{})}
	g.tail[key] = group
	g.mu.Unlock()
	if prev != nil {
		<-prev.done
	}
	g.mu.Lock()
	group.started = true
	g.mu.Unlock()
	flush(group.items)
	g.mu.Lock()
	if g.tail[key] == group {
		delete(g.tail, key)
	}
	close(group.done)
	g.mu.Unlock()
}

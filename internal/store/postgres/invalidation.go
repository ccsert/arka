package postgres

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

type notificationHub struct {
	mu     sync.Mutex
	wg     sync.WaitGroup
	cancel context.CancelFunc
	closed bool
	ready  bool
	subs   map[chan struct{}]string
}

// Each channel is a coalesced wakeup. Durable jobs and generations are read
// after subscription, on reconnect, and periodically if hints were lost.
func (s *Store) listen(ctx context.Context, channel string, wake func()) error {
	h := &s.notifications
	signal := make(chan struct{}, 1)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return context.Canceled
	}
	if h.cancel == nil {
		var bg context.Context
		bg, h.cancel = context.WithCancel(context.Background())
		h.subs = make(map[chan struct{}]string)
		h.wg.Go(func() { s.runListener(bg) })
	}
	h.subs[signal] = channel
	if h.ready {
		signal <- struct{}{}
	}
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.subs, signal); h.mu.Unlock() }()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, open := <-signal:
			if !open {
				return context.Canceled
			}
			wake()
		}
	}
}
func (h *notificationHub) wake(channel string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if channel == "" {
		h.ready = true
	}
	for ch, topic := range h.subs {
		if channel == "" || channel == topic {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}
func (s *Store) runListener(ctx context.Context) {
	for ctx.Err() == nil {
		conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig.Copy())
		if err == nil {
			_, err = conn.Exec(ctx, "LISTEN arka_jobs; LISTEN arka_invalidation")
			if err == nil {
				s.notifications.wake("")
			}
			for err == nil {
				n, e := conn.WaitForNotification(ctx)
				err = e
				if e == nil && (n.Channel != "arka_invalidation" || n.Payload == "routing_rules") {
					s.notifications.wake(n.Channel)
				}
			}
			s.notifications.mu.Lock()
			s.notifications.ready = false
			s.notifications.mu.Unlock()
			closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = conn.Close(closeCtx)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func (h *notificationHub) close() {
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		if h.cancel != nil {
			h.cancel()
		}
		for ch := range h.subs {
			close(ch)
		}
	}
	h.mu.Unlock()
	h.wg.Wait()
}

// Catalog mutations share the notification channel. Only routing generations
// have a listener because catalog readers verify each revision on the primary.
func (s *Store) ListenForRoutingInvalidations(ctx context.Context, wake func()) error {
	return s.listen(ctx, "arka_invalidation", wake)
}
func (s *Store) PolicyGeneration(ctx context.Context, scope string) (int64, error) {
	var generation int64
	err := s.readQueries(ctx).QueryRow(ctx, "SELECT COALESCE((SELECT generation FROM policy_generations WHERE scope_key=$1),0)", scope).Scan(&generation)
	return generation, err
}

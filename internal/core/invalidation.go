package core

import (
	"context"
	"math/rand/v2"
	"time"
)

type policyChangeSource interface {
	ListenForRoutingInvalidations(context.Context, func()) error
	PolicyGeneration(context.Context, string) (int64, error)
}

// Notifications only accelerate eviction. Consumers always compare their
// immutable snapshot against the authoritative generation on the primary.
func (k *Kernel) watchPolicies(store policyChangeSource) {
	wake := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(k.bgCtx)
	defer cancel()
	done := make(chan struct{})
	k.bgWG.Go(func() {
		defer close(done)
		_ = store.ListenForRoutingInvalidations(ctx, func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
	})
	timer := time.NewTimer(policyReconcileDelay())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			<-done
			return
		case <-wake:
		case <-timer.C:
			timer.Reset(policyReconcileDelay())
		}
		if gen, err := store.PolicyGeneration(ctx, "routing_rules"); err == nil {
			k.invalidateRouting(gen)
		}
	}
}
func policyReconcileDelay() time.Duration {
	return 15*time.Second + time.Duration(rand.Int64N(int64(2*time.Second))) - time.Second
}
func (k *Kernel) invalidateRouting(gen int64) {
	if old := k.routingSnapshot.Load(); old != nil && old.generation != gen {
		k.routingSnapshot.CompareAndSwap(old, nil)
	}
}

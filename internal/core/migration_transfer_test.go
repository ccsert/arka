package core

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestMigrationImportsRefillSlotsBeforeSlowItemFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	slowStarted, unblockSlow, refillSeen := make(chan struct{}), make(chan struct{}), make(chan struct{})
	done := make(chan []migrationImportResult, 1)
	var active, peak atomic.Int32
	slowErr := errors.New("slow import result")
	go func() {
		done <- parallelMigrationImports(ctx, 2*migrationBlobConcurrency, func(index int) migrationImportResult {
			n := active.Add(1)
			defer active.Add(-1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			if index == 0 {
				close(slowStarted)
				select {
				case <-unblockSlow:
				case <-ctx.Done():
				}
				return migrationImportResult{err: slowErr}
			}
			if index == migrationBlobConcurrency {
				close(refillSeen)
			}
			return migrationImportResult{}
		})
	}()
	for _, ch := range []chan struct{}{slowStarted, refillSeen} {
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("a free slot did not refill while the first import was blocked")
		}
	}
	select {
	case <-done:
		t.Fatal("import returned before draining the slow object")
	default:
	}
	close(unblockSlow)
	select {
	case results := <-done:
		if len(results) != 2*migrationBlobConcurrency || !errors.Is(results[0].err, slowErr) || peak.Load() > migrationBlobConcurrency {
			t.Fatalf("unexpected ordered results or concurrency cap: len=%d peak=%d", len(results), peak.Load())
		}
	case <-ctx.Done():
		t.Fatal("import did not drain")
	}
}

func TestContentAddressedRunStopsAtPublicationBarrier(t *testing.T) {
	var items []spi.RemoteAsset
	var plans []plannedImport
	for i := range 9 {
		digest := fmt.Sprintf("%064x", i+1)
		items = append(items, spi.RemoteAsset{SHA256: digest})
		plans = append(plans, plannedImport{plan: spi.MigrationAssetPlan{TargetPath: "content/" + digest}})
	}
	items = append(items, items[1])
	plans = append(plans, plans[1])
	inventory := &migrationPageInventory{assets: make(map[string]domain.Asset)}
	if got := contentAddressedRun(items, plans, inventory); got != 9 {
		t.Fatalf("run = %d, want 9 before duplicate", got)
	}
	plans[5].plan.DerivedPaths = []string{"mutable-alias"}
	if got := contentAddressedRun(items, plans, inventory); got != 5 {
		t.Fatalf("run = %d, want 5 before compound publication", got)
	}
	inventory.assets[plans[3].plan.TargetPath] = domain.Asset{}
	if got := contentAddressedRun(items, plans, inventory); got != 3 {
		t.Fatalf("run = %d, want 3 before an existing target", got)
	}
}

func TestParallelMigrationImportsDrainsCanceledWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, migrationBlobConcurrency)
	done := make(chan struct{})
	var invoked atomic.Int32
	go func() {
		parallelMigrationImports(ctx, 100, func(int) migrationImportResult {
			invoked.Add(1)
			started <- struct{}{}
			<-ctx.Done()
			return migrationImportResult{err: ctx.Err()}
		})
		close(done)
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for range migrationBlobConcurrency {
		select {
		case <-started:
		case <-deadline.C:
			t.Fatal("workers did not start")
		}
	}
	cancel()
	select {
	case <-done:
	case <-deadline.C:
		t.Fatal("canceled pool did not drain")
	}
	if got := invoked.Load(); got != migrationBlobConcurrency {
		t.Fatalf("started %d work items, want only the original %d in-flight items", got, migrationBlobConcurrency)
	}
}

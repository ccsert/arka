package postgres

import (
	"context"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"os"
	"testing"
)

func TestLiveRoutingReplicaRevoke(t *testing.T) {
	store, r, _ := usageFixture(t)
	ctx := t.Context()
	rule, err := store.SaveRoutingRule(ctx, domain.RoutingRule{Name: r.Name, Mode: "allow", Matchers: []string{"/private"}})
	if err != nil {
		t.Fatal(err)
	}
	id := domain.NewRepoID()
	proxy, err := store.CreateRepository(ctx, domain.Repository{ID: id, Name: id.String(), PoolID: r.PoolID, Type: domain.RepoTypeProxy, Format: r.Format, RoutingRuleID: &rule.ID, ProxyPolicy: domain.ProxyPolicy{OutboundProxyMode: "inherit"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.DeleteRepository(context.Background(), proxy.ID); err != nil {
			t.Error(err)
		}
		if err := store.DeleteRoutingRule(context.Background(), rule.ID); err != nil {
			t.Error(err)
		}
	}()
	reader, err := Open(ctx, os.Getenv("ARKA_TEST_USAGE_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	k := core.NewKernel(core.KernelOptions{Store: reader})
	defer k.Shutdown(context.Background())
	if err = k.EvaluateProxyPath(ctx, id, "private"); err != nil {
		t.Fatal(err)
	}
	// Stop notification delivery while the old compiled snapshot is still warm.
	if err = k.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "UPDATE routing_rules SET mode='block' WHERE id=$1", rule.ID); err != nil {
		t.Fatal(err)
	}
	if err = k.EvaluateProxyPath(ctx, id, "private"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	rule.Mode = "block"
	if _, err = store.SaveRoutingRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if err = k.EvaluateProxyPath(ctx, id, "private"); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatal(err)
	}
	reader.Close()
	if err = k.EvaluateProxyPath(ctx, id, "public"); err == nil {
		t.Fatal("served cached policy without a primary connection")
	}
	if err = store.DeleteRoutingRule(ctx, rule.ID); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatal(err)
	}
}

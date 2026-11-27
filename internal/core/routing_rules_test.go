package core

import (
	"context"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func (*runtimeAssetStore) RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error) {
	return nil, 0, nil
}
func (*runtimeAssetStore) ListRoutingRules(context.Context) ([]domain.RoutingRule, error) {
	return nil, nil
}
func (*memStore) RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error) {
	return nil, 0, nil
}
func (*memStore) ListRoutingRules(context.Context) ([]domain.RoutingRule, error) {
	return nil, nil
}
func TestRoutingMatchersFullIdentity(t *testing.T) {
	r := domain.RoutingRule{Mode: "block", Matchers: []string{"/packages/private(?:/.*)?", `/index\?q=private`}}
	for path, allow := range map[string]bool{"packages/private": false, "/packages/private/info": false, "/packages/private-extra": true, "index?q=private": false} {
		got, err := TestRoutingRule(r, path)
		if err != nil || got.Allowed != allow {
			t.Fatalf("%s: %+v %v", path, got, err)
		}
	}
}

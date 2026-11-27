package httpapi

import (
	"context"
	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func proxyPolicyOrEmpty(p *api.ProxyPolicy) *api.ProxyPolicy {
	if p == nil {
		return &api.ProxyPolicy{}
	}
	return p
}
func parseRuleBinding(raw *string) (*domain.RoutingRuleID, error) {
	if raw == nil {
		return nil, nil
	}
	if *raw == "" {
		return &domain.RoutingRuleID{}, nil
	}
	id, err := parseSecurityID(*raw, domain.ParseRoutingRuleID)
	return &id, err
}
func ruleInput(b api.RoutingRuleInput) domain.RoutingRule {
	return domain.RoutingRule{Name: b.Name, Description: b.Description, Mode: b.Mode, Matchers: b.Matchers}
}
func ruleDTO(r domain.RoutingRule) api.RoutingRule {
	return api.RoutingRule{ID: r.ID.String(), RoutingRuleInput: api.RoutingRuleInput{Name: r.Name, Description: r.Description, Mode: r.Mode, Matchers: r.Matchers}, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

type GovernancePath struct {
	ID string `path:"id" format:"uuid"`
}
type governanceUpdate[T any] struct {
	GovernancePath
	Body T
}

func governanceRoute[I, O any](s *Server, op huma.Operation, capability string, handle func(context.Context, *I) (*O, error)) {
	huma.Register(s.humaAPI, op, func(ctx context.Context, input *I) (*O, error) {
		if err := s.governancePermission(ctx, capability); err != nil {
			return nil, toAPIError(ctx, err)
		}
		out, err := handle(ctx, input)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return out, nil
	})
}
func (s *Server) governancePermission(ctx context.Context, capability string) error {
	if s.kernel == nil {
		return auth.RequireAdmin(auth.PrincipalFrom(ctx))
	}
	return s.kernel.RequireCapability(ctx, auth.PrincipalFrom(ctx), capability)
}
func (s *Server) registerGovernanceRoutes() {
	s.registerContentSelectors()
	const path = "/routing-rules"
	const manage = "routing:manage"
	governanceRoute(s, securityOp("listRoutingRules", "GET", path, "List routing rules", 200), manage, func(ctx context.Context, _ *struct{}) (*securityBody[api.RoutingRuleList], error) {
		store, err := s.kernel.RoutingRules()
		if err != nil {
			return nil, err
		}
		rules, err := store.ListRoutingRules(ctx)
		if err != nil {
			return nil, err
		}
		return &securityBody[api.RoutingRuleList]{Body: api.RoutingRuleList{Items: mapSecurityItems(rules, ruleDTO), Total: len(rules)}}, nil
	})
	governanceRoute(s, securityOp("createRoutingRule", "POST", path, "Create a routing rule", 201), manage, func(ctx context.Context, in *securityBody[api.RoutingRuleInput]) (*securityBody[api.RoutingRule], error) {
		v, err := s.kernel.SaveRoutingRule(ctx, ruleInput(in.Body))
		return &securityBody[api.RoutingRule]{Body: ruleDTO(v)}, err
	})
	governanceRoute(s, securityOp("getRoutingRule", "GET", path+"/{id}", "Get routing rule", 200), manage, func(ctx context.Context, in *GovernancePath) (*securityBody[api.RoutingRule], error) {
		v, err := s.readRule(ctx, in.ID)
		return &securityBody[api.RoutingRule]{Body: ruleDTO(v)}, err
	})
	governanceRoute(s, securityOp("updateRoutingRule", "PUT", path+"/{id}", "Replace a routing rule", 200), manage, func(ctx context.Context, in *governanceUpdate[api.RoutingRuleInput]) (*securityBody[api.RoutingRule], error) {
		rule := ruleInput(in.Body)
		id, err := parseSecurityID(in.ID, domain.ParseRoutingRuleID)
		if err != nil {
			return nil, err
		}
		rule.ID = id
		v, err := s.kernel.SaveRoutingRule(ctx, rule)
		return &securityBody[api.RoutingRule]{Body: ruleDTO(v)}, err
	})
	governanceRoute(s, securityOp("deleteRoutingRule", "DELETE", path+"/{id}", "Delete an unbound routing rule", 204), manage, func(ctx context.Context, in *GovernancePath) (*struct{}, error) {
		id, err := parseSecurityID(in.ID, domain.ParseRoutingRuleID)
		if err != nil {
			return nil, err
		}
		store, err := s.kernel.RoutingRules()
		if err != nil {
			return nil, err
		}
		return nil, store.DeleteRoutingRule(ctx, id)
	})
	governanceRoute(s, securityOp("testRoutingRule", "POST", path+"/test", "Test a saved or draft rule against a canonical path", 200), manage, func(ctx context.Context, in *securityBody[api.RoutingRuleTestRequest]) (*securityBody[api.RoutingRuleTestResult], error) {
		b := in.Body
		if (b.RuleID == "") == (b.Draft == nil) {
			return nil, domain.InvalidInput("supply one of ruleId or draft")
		}
		var r domain.RoutingRule
		if b.Draft != nil {
			r = domain.RoutingRule{Mode: b.Draft.Mode, Matchers: b.Draft.Matchers}
		} else {
			var err error
			r, err = s.readRule(ctx, b.RuleID)
			if err != nil {
				return nil, err
			}
		}
		result, err := core.TestRoutingRule(r, b.Path)
		if err != nil {
			return nil, err
		}
		return &securityBody[api.RoutingRuleTestResult]{Body: api.RoutingRuleTestResult{Path: result.Path, Allowed: result.Allowed, Matched: result.Matched, Matcher: result.Matcher}}, nil
	})
	const proxy = "/platform/outbound-proxy"
	governanceRoute(s, securityOp("getOutboundProxy", "GET", proxy, "Get system outbound proxy", 200), "", func(ctx context.Context, _ *struct{}) (*securityBody[api.OutboundProxy], error) {
		return s.outboundProxyView(ctx)
	})
	governanceRoute(s, securityOp("updateOutboundProxy", "PUT", proxy, "Update system outbound proxy", 200), "", func(ctx context.Context, in *securityBody[api.UpdateOutboundProxyRequest]) (*securityBody[api.OutboundProxy], error) {
		b := in.Body
		store, err := s.kernel.SystemProxyStore()
		if err != nil {
			return nil, err
		}
		p := domain.SystemProxy{URL: b.URL, Username: b.Username, BypassHosts: b.BypassHosts}
		if err := store.PutSystemProxy(ctx, p, b.Password, core.ValidateSystemProxy); err != nil {
			return nil, err
		}
		return s.outboundProxyView(ctx)
	})
}
func (s *Server) readRule(ctx context.Context, raw string) (domain.RoutingRule, error) {
	id, err := parseSecurityID(raw, domain.ParseRoutingRuleID)
	if err != nil {
		return domain.RoutingRule{}, err
	}
	store, err := s.kernel.RoutingRules()
	if err != nil {
		return domain.RoutingRule{}, err
	}
	return store.GetRoutingRule(ctx, id)
}
func (s *Server) outboundProxyView(ctx context.Context) (*securityBody[api.OutboundProxy], error) {
	store, err := s.kernel.SystemProxyStore()
	if err != nil {
		return nil, err
	}
	p, err := store.GetSystemProxy(ctx)
	if err != nil {
		return nil, err
	}
	n, err := store.SystemProxyUsage(ctx)
	return &securityBody[api.OutboundProxy]{Body: api.OutboundProxy{OutboundProxyConfig: api.OutboundProxyConfig{URL: p.URL, Username: p.Username, BypassHosts: p.BypassHosts}, HasPassword: p.Password != "", RepositoryCount: n}}, err
}

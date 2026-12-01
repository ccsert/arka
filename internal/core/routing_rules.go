package core

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
)

type RoutingStore interface {
	ListRoutingRules(context.Context) ([]domain.RoutingRule, error)
	GetRoutingRule(context.Context, domain.RoutingRuleID) (domain.RoutingRule, error)
	SaveRoutingRule(context.Context, domain.RoutingRule) (domain.RoutingRule, error)
	DeleteRoutingRule(context.Context, domain.RoutingRuleID) error
	RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error)
}

func (k *Kernel) RoutingRules() (RoutingStore, error) {
	s, ok := k.store.(RoutingStore)
	if !ok {
		return nil, domain.StorageError("routing rule store unavailable", nil)
	}
	return s, nil
}

type compiledRule struct {
	rule         domain.RoutingRule
	matchers     []*regexp.Regexp
	decodedQuery bool
}
type routingSnapshot struct {
	generation int64
	rules      map[domain.RoutingRuleID]compiledRule
}
type RoutingResult struct {
	Path, Matcher    string
	Allowed, Matched bool
}

func compileRule(r domain.RoutingRule) (compiledRule, error) {
	var out compiledRule
	if r.Mode != "allow" && r.Mode != "block" {
		return out, domain.InvalidInput("routing rule mode must be allow or block")
	}
	if len(r.Matchers) == 0 || len(r.Matchers) > 128 {
		return out, domain.InvalidInput("expected 1 to 128 routing matchers")
	}
	out.rule = r
	for _, expr := range r.Matchers {
		if len(expr) == 0 || len(expr) > 4096 {
			return out, domain.InvalidInput("routing matcher length must be 1 to 4096 bytes")
		}
		re, err := regexp.Compile("\\A(?:" + expr + ")\\z")
		if err != nil {
			return out, domain.InvalidInput("invalid routing matcher: " + err.Error())
		}
		out.matchers = append(out.matchers, re)
	}
	return out, nil
}
func (r compiledRule) test(raw string) (RoutingResult, error) {
	p, _, _ := strings.Cut(raw, "?")
	if !auth.ValidResourcePath(p) {
		return RoutingResult{}, domain.InvalidInput("invalid routing path")
	}
	result := RoutingResult{Path: "/" + strings.TrimLeft(raw, "/")}
	for i, re := range r.matchers {
		if re.MatchString(result.Path) {
			result.Matched = true
			result.Matcher = r.rule.Matchers[i]
			break
		}
	}
	result.Allowed = result.Matched == (r.rule.Mode == "allow")
	return result, nil
}
func TestRoutingRule(r domain.RoutingRule, path string) (RoutingResult, error) {
	c, err := compileRule(r)
	if err != nil {
		return RoutingResult{}, err
	}
	return c.test(path)
}
func (k *Kernel) SaveRoutingRule(ctx context.Context, r domain.RoutingRule) (domain.RoutingRule, error) {
	if _, err := compileRule(r); err != nil {
		return domain.RoutingRule{}, err
	}
	s, err := k.RoutingRules()
	if err != nil {
		return domain.RoutingRule{}, err
	}
	return s.SaveRoutingRule(ctx, r)
}

// EvaluateProxyPath checks the current binding and generation before using
// compiled RE2 matchers, including when the candidate is already cached.
func (k *Kernel) EvaluateProxyPath(ctx context.Context, id domain.RepoID, path string) error {
	check, err := k.proxyPathCheck(ctx, id)
	if err != nil || check == nil {
		return err
	}
	return check(ctx, path)
}

func (k *Kernel) proxyPathCheck(ctx context.Context, id domain.RepoID) (func(context.Context, string) error, error) {
	s, ok := k.store.(interface {
		RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error)
		ListRoutingRules(context.Context) ([]domain.RoutingRule, error)
	})
	if !ok {
		return nil, domain.StorageError("routing rule authority unavailable", nil)
	}
	var check func(context.Context, string) error
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		id, gen, err := s.RoutingBinding(ctx, id)
		if err != nil || id == nil {
			return err
		}
		snap := k.routingSnapshot.Load()
		if snap == nil || snap.generation != gen {
			rules, err := s.ListRoutingRules(ctx)
			if err != nil {
				return err
			}
			decoded, err := k.decodedQueryRules(ctx)
			if err != nil {
				return err
			}
			snap = &routingSnapshot{gen, make(map[domain.RoutingRuleID]compiledRule, len(rules))}
			for _, r := range rules {
				c, err := compileRule(r)
				if err != nil {
					return err
				}
				_, c.decodedQuery = decoded[r.ID]
				snap.rules[r.ID] = c
			}
			k.routingSnapshot.Store(snap)
		}
		rule, ok := snap.rules[*id]
		if !ok {
			return domain.InvalidState("bound routing rule unavailable")
		}
		check = rule.authorize
		return nil
	})
	return check, err
}

func (rule compiledRule) authorize(ctx context.Context, path string) error {
	if q, ok := ctx.Value(routingQueryKey{}).(string); ok && !strings.Contains(path, "?") {
		if rule.decodedQuery {
			var err error
			q, err = url.QueryUnescape(q)
			if err != nil || !utf8.ValidString(q) {
				return domain.Forbidden("routing rule requires valid query encoding")
			}
		}
		path += "?" + q
	}
	result, err := rule.test(path)
	if err != nil {
		return err
	}
	if !result.Allowed {
		return domain.Forbidden("path blocked by routing rule " + rule.rule.Name)
	}
	return nil
}

func (k *Kernel) decodedQueryRules(ctx context.Context) (map[domain.RoutingRuleID]struct{}, error) {
	store, ok := k.store.(interface {
		RoutingRulesWithDecodedQuery(context.Context) ([]domain.RoutingRuleID, error)
	})
	if !ok {
		return nil, nil
	}
	ids, err := store.RoutingRulesWithDecodedQuery(ctx)
	if err != nil {
		return nil, err
	}
	rules := make(map[domain.RoutingRuleID]struct{}, len(ids))
	for _, id := range ids {
		rules[id] = struct{}{}
	}
	return rules, nil
}

type routingQueryKey struct{}

// WithRoutingQuery carries the original query through the protocol's canonical
// path parsing. Rules match query order and escaping as sent by the client.
func WithRoutingQuery(ctx context.Context, query string) context.Context {
	if query == "" {
		return ctx
	}
	return context.WithValue(ctx, routingQueryKey{}, query)
}

// WithoutRoutingQuery detaches the parent's query from a derived asset check.
func (*Kernel) WithoutRoutingQuery(ctx context.Context) context.Context {
	if ctx.Value(routingQueryKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, routingQueryKey{}, nil)
}

type proxyResourcePathKey struct{}
type proxyResourcePath struct{ cache, canonical string }

// WithProxyResourcePath binds a protocol's private cache key to the public
// resource path that routing rules should evaluate.
func WithProxyResourcePath(ctx context.Context, cachePath, canonicalPath string) context.Context {
	return context.WithValue(ctx, proxyResourcePathKey{}, proxyResourcePath{cachePath, canonicalPath})
}

func (k *Kernel) authorizeProxyPath(ctx context.Context, repo domain.Repository, path string) error {
	if repo.Type != domain.RepoTypeProxy {
		return nil
	}
	return k.EvaluateProxyPath(ctx, repo.ID, k.canonicalProxyPath(ctx, repo, path))
}

func (k *Kernel) canonicalProxyPath(ctx context.Context, repo domain.Repository, path string) string {
	if resource, ok := ctx.Value(proxyResourcePathKey{}).(proxyResourcePath); ok && path == resource.cache {
		path = resource.canonical
	}
	if k.formats != nil {
		if driver, ok := k.formats.Get(repo.Format); ok {
			rel, query, hasQuery := strings.Cut(path, "?")
			if canonical, _, err := driver.ParsePath(rel); err == nil {
				path = canonical
				if hasQuery {
					path += "?" + query
				}
			}
		}
	}
	return path
}

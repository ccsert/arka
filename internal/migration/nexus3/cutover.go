package nexus3

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type nexusCutoverSettings struct {
	Name, Format, Type string
	Online             *bool
	nexusCutoverAttributes
	Attributes nexusCutoverAttributes
}
type nexusCutoverAttributes struct {
	Storage         struct{ WritePolicy string }
	Proxy           struct{ RemoteURL string }
	RoutingRuleName *string
}

type nexusSelector struct{ Name, Description, Type, Expression string }
type nexusRoutingRule struct {
	Name, Description, Mode string
	Matchers                []string
}

func cutoverItem(kind spi.MigrationItemKind, key string, status spi.MigrationItemStatus, reason string) spi.MigrationItem {
	return spi.MigrationItem{Kind: kind, Key: key, Status: status, Reason: reason}
}

func expressionExcerpt(value string) string {
	value = strings.ReplaceAll(value, "\x00", "�")
	if len(value) <= 1024 {
		return value
	}
	end := 1024
	for !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end] + "…"
}

func (d *Driver) PlanCutover(ctx context.Context, src domain.MigrationSource, name string, target domain.Repository) (spi.MigrationCutoverPlan, error) {
	var plan spi.MigrationCutoverPlan
	d.planCutoverRepository(ctx, src, name, target, &plan)
	data, err := d.readCutoverSecurity(ctx, src)
	if err != nil {
		plan.Items = append(plan.Items, cutoverItem(spi.MigrationRepository, "security_export", spi.MigrationBlocked, err.Error()))
		return plan, ctx.Err()
	}
	plan.SecurityReadable = true
	plan.Items = append(plan.Items, cutoverItem(spi.MigrationRepository, "security_export", spi.MigrationSucceeded, ""))
	planSecurity(&plan, data, name, target)
	return plan, ctx.Err()
}

func (d *Driver) planCutoverRepository(ctx context.Context, src domain.MigrationSource, name string, target domain.Repository, plan *spi.MigrationCutoverPlan) {
	item := cutoverItem(spi.MigrationRepository, "repository", spi.MigrationSucceeded, "")
	defer func() { plan.Items = append(plan.Items, item) }()
	var settings nexusCutoverSettings
	endpoint := "repositories/" + url.PathEscape(name)
	if _, err := d.probe(ctx, src, endpoint, &settings); err != nil {
		item.Status, item.Reason = spi.MigrationBlocked, err.Error()
		return
	}
	if settings.Name != name || normalizeNexusFormat(settings.Format) != target.Format || !strings.EqualFold(settings.Type, string(target.Type)) {
		item.Status, item.Reason = spi.MigrationBlocked, "Nexus export differs from the requested repository name, type or target format"
		return
	}
	if settings.Online == nil || !*settings.Online || !target.Online {
		item.Status, item.Reason = spi.MigrationBlocked, "source and target repositories must both be online"
		return
	}
	routing := settings.RoutingRuleName
	if routing == nil {
		routing = settings.Attributes.RoutingRuleName
	}
	// The format-specific proxy API is the authoritative source of routing
	// bindings. Generic repository details can omit routingRuleName.
	if target.Type == domain.RepoTypeProxy {
		endpoint = "repositories/" + url.PathEscape(settings.Format) + "/proxy/" + url.PathEscape(name)
		var proxy nexusCutoverSettings
		if _, err := d.probe(ctx, src, endpoint, &proxy); err != nil {
			item.Status, item.Reason = spi.MigrationBlocked, err.Error()
			return
		}
		if proxy.RoutingRuleName != nil || routing == nil {
			routing = proxy.RoutingRuleName
		}
		upstream := proxy.Proxy.RemoteURL
		if target.Upstream == nil || upstream == "" || !sameUpstream(target.Upstream.URL, upstream) {
			item.Status, item.Reason = spi.MigrationBlocked, "target proxy upstream differs from Nexus"
			return
		}
	}
	var rules []nexusRoutingRule
	if _, err := d.probe(ctx, src, "routing-rules", &rules); err != nil || rules == nil {
		item.Status, item.Reason = spi.MigrationBlocked, "Nexus routing rule inventory is unavailable"
		if err != nil {
			item.Reason = err.Error()
		}
		return
	}
	found := routing == nil || *routing == ""
	for _, rule := range rules {
		entry := cutoverItem(spi.MigrationRouting, rule.Name, spi.MigrationSkipped, "rule is not bound to this repository")
		if rule.Name == "" {
			item.Status, item.Reason = spi.MigrationBlocked, "Nexus routing inventory contains an unnamed rule"
			return
		}
		if routing != nil && *routing != "" && rule.Name == *routing {
			if found {
				item.Status, item.Reason = spi.MigrationBlocked, "Nexus routing inventory contains duplicate bindings"
				return
			}
			found = true
			entry.Status, entry.Reason = spi.MigrationSucceeded, ""
			converted, err := convertRoutingRule(rule, target.Type)
			if err != nil {
				entry.Status, entry.Reason = spi.MigrationBlocked, err.Error()
				entry.Expression = expressionExcerpt(strings.Join(rule.Matchers, "\n"))
				item.Status, item.Reason = spi.MigrationBlocked, "bound routing rule cannot be migrated equivalently"
			} else {
				plan.Routing = &converted
			}
		}
		plan.Items = append(plan.Items, entry)
	}
	if !found {
		item.Status, item.Reason = spi.MigrationBlocked, "bound Nexus routing rule is absent from the export"
	}
	switch target.Type {
	case domain.RepoTypeHosted:
		raw := settings.Storage.WritePolicy
		if raw == "" {
			raw = settings.Attributes.Storage.WritePolicy
		}
		if raw == "" {
			var hosted nexusCutoverSettings
			p, err := d.probe(ctx, src, "repositories/"+url.PathEscape(settings.Format)+"/hosted/"+url.PathEscape(name), &hosted)
			if err == nil {
				raw = hosted.Storage.WritePolicy
			} else if p.status != http.StatusNotFound {
				item.Status, item.Reason = spi.MigrationBlocked, err.Error()
			}
		}
		plan.WritePolicy = domain.WritePolicy(strings.ToLower(raw))
		if !plan.WritePolicy.Valid() {
			item.Status, item.Reason = spi.MigrationBlocked, "Nexus hosted write policy is unavailable or unsupported"
		}
	case domain.RepoTypeGroup:
		if item.Status == spi.MigrationSucceeded {
			item.Status, item.Reason = spi.MigrationManual, "confirm group member order and effective access across every target member"
		}
	}
	plan.RepositoryValid = item.Status == spi.MigrationSucceeded
}

func sameUpstream(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

func convertRoutingRule(rule nexusRoutingRule, targetType domain.RepoType) (domain.RoutingRule, error) {
	result := domain.RoutingRule{Name: rule.Name, Description: rule.Description, Mode: strings.ToLower(rule.Mode)}
	if targetType != domain.RepoTypeProxy || result.Mode != "allow" && result.Mode != "block" || len(rule.Matchers) == 0 || len(rule.Matchers) > 128 {
		return result, fmt.Errorf("unsupported routing rule binding, mode or matcher count")
	}
	for _, matcher := range rule.Matchers {
		expr, err := portableRoutingPattern(matcher)
		if err != nil {
			return result, err
		}
		result.Matchers = append(result.Matchers, expr)
	}
	return result, nil
}

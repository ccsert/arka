package nexus3

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type nexusRole struct {
	ID, Source        string
	Roles, Privileges []string
	ReadOnly          bool
}
type nexusPrivilege struct {
	Name, Type, Format, Repository, ContentSelector string
	Pattern                                         string
	Actions                                         []string
	ReadOnly                                        bool
}
type nexusUser struct {
	UserID, FirstName, LastName, EmailAddress, Source, Status string
	Roles, ExternalRoles                                      []string
}
type nexusSecurity struct {
	roles      []nexusRole
	privileges []nexusPrivilege
	selectors  []nexusSelector
	users      []nexusUser
	realms     []string
	anonymous  struct {
		Enabled *bool
		UserID  string
	}
}

func (d *Driver) readCutoverSecurity(ctx context.Context, src domain.MigrationSource) (data nexusSecurity, err error) {
	var sources []struct{ ID string }
	checks := []struct {
		path string
		out  any
	}{
		{"security/roles", &data.roles},
		{"security/privileges", &data.privileges},
		{"security/content-selectors", &data.selectors},
		{"security/user-sources", &sources},
		{"security/realms/active", &data.realms},
		{"security/anonymous", &data.anonymous},
	}
	for _, check := range checks {
		if _, err := d.probe(ctx, src, check.path, check.out); err != nil {
			return data, err
		}
	}
	if data.roles == nil || data.privileges == nil || data.selectors == nil || sources == nil || data.realms == nil || data.anonymous.Enabled == nil {
		return data, domain.UpstreamError("Nexus security export contains a missing collection or anonymous access setting", nil)
	}
	sourceIDs := map[string]bool{"default": true}
	for _, source := range sources {
		if source.ID == "" {
			return data, domain.UpstreamError("Nexus security export contains an empty user source", nil)
		}
		sourceIDs[source.ID] = true
	}
	for id := range sourceIDs {
		var users []nexusUser
		if _, err := d.probe(ctx, src, "security/users?"+url.Values{"source": {id}}.Encode(), &users); err != nil {
			return data, err
		}
		if users == nil {
			return data, domain.UpstreamError("Nexus security export contains a missing user list", nil)
		}
		for _, u := range users {
			if u.Source != id {
				return data, domain.UpstreamError("Nexus returned a user from an unexpected source", nil)
			}
		}
		data.users = append(data.users, users...)
	}
	if duplicateOrBlank(data.users, func(v nexusUser) string { return v.Source + "/" + v.UserID }) ||
		duplicateOrBlank(data.roles, func(v nexusRole) string { return v.ID }) ||
		duplicateOrBlank(data.privileges, func(v nexusPrivilege) string { return v.Name }) ||
		duplicateOrBlank(data.selectors, func(v nexusSelector) string { return v.Name }) {
		return data, domain.UpstreamError("Nexus security export contains empty or duplicate entity identifiers", nil)
	}
	return data, nil
}

func duplicateOrBlank[T any](items []T, key func(T) string) bool {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		k := key(item)
		if strings.TrimSpace(k) == "" || strings.ContainsRune(k, 0) || seen[k] {
			return true
		}
		seen[k] = true
	}
	return false
}

func planSecurity(plan *spi.MigrationCutoverPlan, data nexusSecurity, repo string, target domain.Repository, collector string) {
	if *data.anonymous.Enabled {
		plan.Items = append(plan.Items, cutoverItem(spi.MigrationRepository, "anonymous_access", spi.MigrationManual,
			"Nexus anonymous identity requires an explicit equivalent Arka access policy"))
	}
	for _, realm := range data.realms {
		if !slices.Contains([]string{"NexusAuthenticatingRealm", "NexusAuthorizingRealm", "DockerToken", "NpmToken", "NuGetApiKey"}, realm) {
			plan.Items = append(plan.Items, cutoverItem(spi.MigrationRepository, "realm:"+realm, spi.MigrationManual,
				"Nexus authentication or default-role realm requires explicit Arka configuration"))
		}
	}
	selectors := make(map[string]bool, len(data.selectors))
	for _, sel := range data.selectors {
		item := cutoverItem(spi.MigrationSelector, sel.Name, spi.MigrationSucceeded, "")
		expr, err := portableSelector(sel.Type, sel.Expression)
		if err != nil {
			item.Status, item.Reason, item.Expression = spi.MigrationManual, err.Error(), expressionExcerpt(sel.Expression)
		} else {
			plan.Selectors = append(plan.Selectors, domain.ContentSelector{Name: sel.Name, Description: sel.Description, Expression: expr})
			selectors[sel.Name] = true
		}
		plan.Items = append(plan.Items, item)
	}

	members := make(map[string][]string)
	roles := make(map[string]nexusRole, len(data.roles))
	for _, role := range data.roles {
		roles[role.ID] = role
	}
	privileges := make(map[string]nexusPrivilege, len(data.privileges))
	for _, p := range data.privileges {
		privileges[p.Name] = p
	}
	for _, user := range data.users {
		key := user.UserID
		if user.Source != "default" {
			key = user.Source + ":" + key
		}
		item := cutoverItem(spi.MigrationUser, key, spi.MigrationManual, "")
		switch {
		case user.UserID == "" || strings.TrimSpace(user.UserID) != user.UserID || strings.ContainsRune(user.UserID, 0):
			item.Key = user.Source + ":" + user.UserID
			item.Reason = "Nexus returned an unsupported user identifier"
		case user.UserID == data.anonymous.UserID && user.Source == "default":
			item.Status, item.Reason = spi.MigrationSkipped, "Nexus anonymous identity is governed by anonymous access settings"
		case user.Source != "default" || len(user.ExternalRoles) != 0:
			item.Reason = "external user and role memberships require explicit identity mapping"
		case user.Status != "active" && user.Status != "disabled":
			item.Reason = "unsupported Nexus account status: " + user.Status
		case user.UserID == collector && isNexusBootstrapAdmin(user, roles["nx-admin"], privileges["nx-all"]):
			builtin := cutoverUser(user)
			builtin.RequireExistingAdministrator = true
			plan.Users = append(plan.Users, builtin)
			continue
		case len(user.Roles) == 0:
			// User entries still migrate even when they carry no grants.
			plan.Users = append(plan.Users, cutoverUser(user))
			continue
		default:
			plan.Users = append(plan.Users, cutoverUser(user))
			for _, role := range uniqueStrings(user.Roles) {
				members[role] = append(members[role], user.UserID)
			}
			continue
		}
		plan.Items = append(plan.Items, item)
	}
	for role := range members {
		if _, ok := roles[role]; !ok {
			plan.Items = append(plan.Items, cutoverItem(spi.MigrationRole, role, spi.MigrationManual, "role assigned to a user is absent from the Nexus role export"))
		}
	}

	items := make(map[string]spi.MigrationItem, len(data.privileges))
	for _, p := range data.privileges {
		items[p.Name] = cutoverItem(spi.MigrationPrivilege, p.Name, spi.MigrationSkipped, "privilege is unused or outside this repository")
	}
	for _, role := range data.roles {
		team := spi.MigrationCutoverTeam{Key: role.ID, Members: members[role.ID]}
		if len(team.Members) == 0 {
			plan.Items = append(plan.Items, cutoverItem(spi.MigrationRole, role.ID, spi.MigrationSkipped, "role has no directly mapped local members"))
			continue
		}
		keys, failure := rolePrivileges(role.ID, roles)
		if failure == "" {
			team.Grants, failure = roleGrants(keys, privileges, items, selectors, repo, target)
		}
		if failure != "" {
			plan.Items = append(plan.Items, cutoverItem(spi.MigrationRole, role.ID, spi.MigrationManual, failure))
			continue
		}
		plan.Teams = append(plan.Teams, team)
	}
	for _, item := range items {
		plan.Items = append(plan.Items, item)
	}
}

// Recognize only Nexus's built-in local collector. Its role must already
// exist on the target; a migration must never create or elevate an admin.
func isNexusBootstrapAdmin(user nexusUser, role nexusRole, privilege nexusPrivilege) bool {
	return user.UserID == "admin" && user.Source == "default" && user.Status == "active" &&
		len(user.ExternalRoles) == 0 && slices.Equal(user.Roles, []string{"nx-admin"}) &&
		role.ID == "nx-admin" && role.Source == "default" && role.ReadOnly && len(role.Roles) == 0 &&
		slices.Equal(role.Privileges, []string{"nx-all"}) &&
		privilege.Name == "nx-all" && privilege.Type == "wildcard" && privilege.Pattern == "nexus:*" && privilege.ReadOnly
}

func cutoverUser(user nexusUser) spi.MigrationCutoverUser {
	return spi.MigrationCutoverUser{Key: user.UserID, DisplayName: strings.TrimSpace(user.FirstName + " " + user.LastName),
		Email: user.EmailAddress, Disabled: user.Status == "disabled"}
}

func uniqueStrings(items []string) []string {
	copy := slices.Clone(items)
	slices.Sort(copy)
	return slices.Compact(copy)
}

func rolePrivileges(id string, roles map[string]nexusRole) ([]string, string) {
	seen, visiting := make(map[string]bool), make(map[string]bool)
	var privileges []string
	var visit func(string, int) string
	visit = func(key string, depth int) string {
		if visiting[key] || depth > 64 {
			return "Nexus role inheritance contains a cycle or exceeds its depth limit"
		}
		if seen[key] {
			return ""
		}
		role, ok := roles[key]
		if !ok || role.Source != "default" && role.Source != "Nexus" && role.Source != "" {
			return "inherited role is missing or uses an external authority: " + key
		}
		visiting[key] = true
		for _, child := range role.Roles {
			if reason := visit(child, depth+1); reason != "" {
				return reason
			}
		}
		visiting[key], seen[key] = false, true
		privileges = append(privileges, role.Privileges...)
		return ""
	}
	failure := visit(id, 0)
	return uniqueStrings(privileges), failure
}

func roleGrants(keys []string, privileges map[string]nexusPrivilege, items map[string]spi.MigrationItem, selectors map[string]bool,
	repo string, target domain.Repository) ([]spi.MigrationCutoverGrant, string) {
	type actionSet struct {
		actions []string
		keys    []string
	}
	grouped := make(map[string]actionSet)
	var failure string
	for _, key := range keys {
		p, ok := privileges[key]
		if !ok {
			items[key] = cutoverItem(spi.MigrationPrivilege, key, spi.MigrationManual, "privilege is absent from the Nexus export")
			failure = "one or more privileges cannot be mapped equivalently"
			continue
		}
		scope, relevant, reason := privilegeScope(p, selectors, repo, target)
		if !relevant {
			continue
		}
		if reason != "" {
			items[key] = cutoverItem(spi.MigrationPrivilege, key, spi.MigrationManual, reason)
			failure = "one or more privileges cannot be mapped equivalently"
			continue
		}
		set := grouped[scope]
		set.keys = append(set.keys, key)
		for _, action := range p.Actions {
			set.actions = append(set.actions, strings.ToLower(action))
		}
		grouped[scope] = set
	}
	var grants []spi.MigrationCutoverGrant
	for scope, set := range grouped {
		actions := uniqueStrings(set.actions)
		var permission domain.Permission
		if slices.Equal(actions, []string{"browse", "read"}) {
			permission = domain.PermRead
		} else if target.Type == domain.RepoTypeHosted && (slices.Contains(actions, "all") && len(actions) == 1 ||
			slices.Equal(actions, []string{"add", "browse", "delete", "edit", "read"})) {
			permission = domain.PermWrite
		}
		for _, key := range set.keys {
			if permission == "" {
				items[key] = cutoverItem(spi.MigrationPrivilege, key, spi.MigrationManual,
					fmt.Sprintf("Nexus actions %v have no equivalent Arka permission", actions))
				failure = "one or more privilege action sets cannot be mapped equivalently"
			} else if items[key].Status != spi.MigrationManual {
				items[key] = cutoverItem(spi.MigrationPrivilege, key, spi.MigrationSucceeded, "")
			}
		}
		if permission != "" {
			grants = append(grants, spi.MigrationCutoverGrant{Permission: permission, Selector: scope})
		}
	}
	slices.SortFunc(grants, func(a, b spi.MigrationCutoverGrant) int { return strings.Compare(a.Selector, b.Selector) })
	return grants, failure
}

func privilegeScope(p nexusPrivilege, selectors map[string]bool, repo string, target domain.Repository) (string, bool, string) {
	kind := strings.ReplaceAll(strings.ToLower(p.Type), "_", "-")
	if kind != "repository-view" && kind != "repository-content-selector" {
		return "", true, "privilege type " + p.Type + " has no equivalent Arka capability or repository grant"
	}
	if p.Repository == "" || p.Format == "" {
		return "", true, "privilege scope is missing from the Nexus export"
	}
	if p.Repository != "*" && p.Repository != repo || p.Format != "*" && normalizeNexusFormat(p.Format) != target.Format {
		return "", false, ""
	}
	if len(p.Actions) == 0 {
		return "", true, "privilege action list is missing from the Nexus export"
	}
	if kind == "repository-content-selector" {
		if !selectors[p.ContentSelector] {
			return "", true, "content selector " + p.ContentSelector + " could not be converted"
		}
		// Several formats store and authorize paths under different names
		// than Nexus (such as OCI manifest aliases). Require path parity first.
		if !slices.Contains([]string{"raw", "maven"}, target.Format) {
			return "", true, "selector path equivalence is unavailable for this repository format"
		}
		return p.ContentSelector, true, ""
	}
	if p.ContentSelector != "" {
		return "", true, "repository-view privilege has an unexpected selector"
	}
	return "", true, ""
}

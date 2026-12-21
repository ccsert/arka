package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/ldapclient"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type rbacResponse[T any] struct{ Body T }

type TeamPath struct {
	ID string `path:"id" format:"uuid"`
}

func (p TeamPath) parse() (domain.TeamID, error) {
	id, err := domain.ParseTeamID(p.ID)
	if err != nil || id.IsZero() {
		return id, domain.InvalidInput("invalid team id")
	}
	return id, nil
}

type teamMemberPath struct {
	TeamPath
	UserID string `path:"userId" format:"uuid"`
}

type ldapPath struct {
	ID string `path:"id" format:"uuid"`
}

func (p ldapPath) parse() (domain.LDAPProviderID, error) {
	id, err := domain.ParseLDAPProviderID(p.ID)
	if err != nil || id.IsZero() {
		return id, domain.InvalidInput("invalid LDAP provider id")
	}
	return id, nil
}

func registerAdminRBAC[S, I, O any](s *Server, resource func(*Server) S, tag, id, method, path string, status int, handle func(context.Context, S, *I) (*O, error)) {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: id, Method: method, Path: path, DefaultStatus: status, Tags: []string{tag},
	}, func(ctx context.Context, input *I) (*O, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		out, err := handle(ctx, resource(s), input)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return out, nil
	})
}

func (s *Server) teams() spi.TeamStore {
	if s.kernel != nil {
		store, _ := s.kernel.Store().(spi.TeamStore)
		return store
	}
	return nil
}

func (s *Server) ldapProviders() spi.LDAPStore {
	if s.kernel != nil {
		store, _ := s.kernel.Store().(spi.LDAPStore)
		return store
	}
	return nil
}

func (s *Server) registerRBACRoutes() {
	const teamsPath = "/api/v1/teams"
	const teamDetailPath = teamsPath + "/{id}"
	const memberPath = teamDetailPath + "/members/{userId}"
	const providersPath = "/api/v1/auth/ldap/providers"
	const providerDetailPath = providersPath + "/{id}"

	registerAdminRBAC(s, (*Server).teams, "Teams", "listTeams", http.MethodGet, teamsPath, http.StatusOK, listTeams)
	registerAdminRBAC(s, (*Server).teams, "Teams", "createTeam", http.MethodPost, teamsPath, http.StatusCreated, func(ctx context.Context, store spi.TeamStore, in *struct{ Body api.CreateTeamRequest }) (*rbacResponse[api.Team], error) {
		out, err := createTeam(ctx, store, in)
		if err == nil && out != nil {
			s.recordPrincipalAudit(ctx, "team.create", "team", out.Body.ID, "success", teamAuditDetail{
				ResourceName: out.Body.Name, Role: out.Body.Role, Capabilities: out.Body.Capabilities,
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})
	registerAdminRBAC(s, (*Server).teams, "Teams", "getTeam", http.MethodGet, teamDetailPath, http.StatusOK, getTeam)
	registerAdminRBAC(s, (*Server).teams, "Teams", "updateTeam", http.MethodPatch, teamDetailPath, http.StatusOK, func(ctx context.Context, store spi.TeamStore, in *struct {
		TeamPath
		Body api.UpdateTeamRequest
	}) (*rbacResponse[api.Team], error) {
		out, err := updateTeam(ctx, store, in)
		if err == nil && out != nil {
			s.recordPrincipalAudit(ctx, "team.update", "team", out.Body.ID, "success", teamAuditDetail{
				ResourceName: out.Body.Name, Role: out.Body.Role, Capabilities: out.Body.Capabilities,
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})
	registerAdminRBAC(s, (*Server).teams, "Teams", "deleteTeam", http.MethodDelete, teamDetailPath, http.StatusNoContent, func(ctx context.Context, store spi.TeamStore, in *TeamPath) (*struct{}, error) {
		out, err := deleteTeam(ctx, store, in)
		if err == nil {
			s.recordPrincipalAudit(ctx, "team.delete", "team", in.ID, "success", teamAuditDetail{
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})
	registerAdminRBAC(s, (*Server).teams, "Teams", "addTeamMember", http.MethodPut, memberPath, http.StatusNoContent, func(ctx context.Context, store spi.TeamStore, in *teamMemberPath) (*struct{}, error) {
		out, err := teamMembership(true)(ctx, store, in)
		if err == nil {
			s.recordPrincipalAudit(ctx, "team.member.add", "team", in.ID, "success", teamAuditDetail{
				MemberUserID: in.UserID, ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})
	registerAdminRBAC(s, (*Server).teams, "Teams", "removeTeamMember", http.MethodDelete, memberPath, http.StatusNoContent, func(ctx context.Context, store spi.TeamStore, in *teamMemberPath) (*struct{}, error) {
		out, err := teamMembership(false)(ctx, store, in)
		if err == nil {
			s.recordPrincipalAudit(ctx, "team.member.remove", "team", in.ID, "success", teamAuditDetail{
				MemberUserID: in.UserID, ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})

	registerAdminRBAC(s, (*Server).ldapProviders, "LDAP", "listLDAPProviders", http.MethodGet, providersPath, http.StatusOK, listLDAPProviders)
	registerAdminRBAC(s, (*Server).ldapProviders, "LDAP", "upsertLDAPProvider", http.MethodPost, providersPath, http.StatusOK, func(ctx context.Context, store spi.LDAPStore, in *struct{ Body api.UpsertLDAPProviderRequest }) (*rbacResponse[api.LDAPProvider], error) {
		out, err := upsertLDAPProvider(ctx, store, in)
		if err == nil && out != nil {
			en := out.Body.Enabled
			s.recordPrincipalAudit(ctx, "ldap_provider.upsert", "ldap_provider", out.Body.ID, "success", idpAuditDetail{
				ResourceName: out.Body.Name, Host: out.Body.URL, Enabled: &en,
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})
	registerAdminRBAC(s, (*Server).ldapProviders, "LDAP", "deleteLDAPProvider", http.MethodDelete, providerDetailPath, http.StatusNoContent, func(ctx context.Context, store spi.LDAPStore, in *ldapPath) (*struct{}, error) {
		out, err := deleteLDAPProvider(ctx, store, in)
		if err == nil {
			s.recordPrincipalAudit(ctx, "ldap_provider.delete", "ldap_provider", in.ID, "success", idpAuditDetail{
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
		}
		return out, err
	})
	registerAdminRBAC(s, func(s *Server) *auth.LDAPService { return s.ldap }, "LDAP", "testLDAPProvider", http.MethodPost, providerDetailPath+"/test", http.StatusOK, testLDAPProvider)
}

func listTeams(ctx context.Context, store spi.TeamStore, _ *struct{}) (*rbacResponse[api.TeamList], error) {
	if store == nil {
		return nil, domain.InvalidState("team store unavailable")
	}
	teams, err := store.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]api.Team, 0, len(teams))
	for _, t := range teams {
		items = append(items, mapTeam(t))
	}
	return &rbacResponse[api.TeamList]{Body: api.TeamList{Items: items, Total: len(items)}}, nil
}

func createTeam(ctx context.Context, store spi.TeamStore, input *struct{ Body api.CreateTeamRequest }) (*rbacResponse[api.Team], error) {
	if store == nil {
		return nil, domain.InvalidState("team store unavailable")
	}
	in := input.Body
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, domain.InvalidInput("team name is required")
	}
	if err := validateCapabilities(in.Capabilities); err != nil {
		return nil, err
	}
	team, err := store.CreateTeam(ctx, domain.Team{Capabilities: in.Capabilities, Name: name, Description: in.Description, Role: domain.Role(in.Role), ExternalGroups: in.ExternalGroups})
	if err != nil {
		return nil, err
	}
	return &rbacResponse[api.Team]{Body: mapTeam(team)}, nil
}

func getTeam(ctx context.Context, store spi.TeamStore, input *TeamPath) (*rbacResponse[api.TeamDetail], error) {
	if store == nil {
		return nil, domain.InvalidState("team store unavailable")
	}
	id, err := input.parse()
	if err != nil {
		return nil, err
	}
	t, err := store.GetTeam(ctx, id)
	if err != nil {
		return nil, err
	}
	members, err := store.ListTeamMembers(ctx, id)
	if err != nil {
		return nil, err
	}
	items := make([]api.TeamMember, 0, len(members))
	for _, m := range members {
		items = append(items, api.TeamMember{
			TeamID: m.TeamID.String(), UserID: m.UserID.String(), Username: m.Username,
			DisplayName: m.DisplayName, Email: m.Email, UserRole: string(m.UserRole), Source: m.Source, CreatedAt: m.CreatedAt,
		})
	}
	t.MemberCount = len(items)
	return &rbacResponse[api.TeamDetail]{Body: api.TeamDetail{Team: mapTeam(t), Members: items}}, nil
}

func updateTeam(ctx context.Context, store spi.TeamStore, input *struct {
	TeamPath
	Body api.UpdateTeamRequest
}) (*rbacResponse[api.Team], error) {
	if store == nil {
		return nil, domain.InvalidState("team store unavailable")
	}
	id, err := input.parse()
	if err != nil {
		return nil, err
	}
	t, err := store.GetTeam(ctx, id)
	if err != nil {
		return nil, err
	}
	if input.Body.Name != nil {
		t.Name = strings.TrimSpace(*input.Body.Name)
		if t.Name == "" {
			return nil, domain.InvalidInput("team name is required")
		}
	}
	if input.Body.Description != nil {
		t.Description = *input.Body.Description
	}
	if input.Body.Role != nil {
		t.Role = domain.Role(*input.Body.Role)
	}
	if input.Body.ExternalGroups != nil {
		t.ExternalGroups = input.Body.ExternalGroups
	}
	if input.Body.Capabilities != nil {
		if err := validateCapabilities(*input.Body.Capabilities); err != nil {
			return nil, err
		}
		t.Capabilities = *input.Body.Capabilities
	}
	t, err = store.UpdateTeam(ctx, t)
	if err != nil {
		return nil, err
	}
	return &rbacResponse[api.Team]{Body: mapTeam(t)}, nil
}

func deleteTeam(ctx context.Context, store spi.TeamStore, input *TeamPath) (*struct{}, error) {
	if store == nil {
		return nil, domain.InvalidState("team store unavailable")
	}
	id, err := input.parse()
	if err != nil {
		return nil, err
	}
	return &struct{}{}, store.DeleteTeam(ctx, id)
}

func teamMembership(add bool) func(context.Context, spi.TeamStore, *teamMemberPath) (*struct{}, error) {
	return func(ctx context.Context, store spi.TeamStore, input *teamMemberPath) (*struct{}, error) {
		if store == nil {
			return nil, domain.InvalidState("team store unavailable")
		}
		team, err := input.parse()
		if err != nil {
			return nil, err
		}
		user, err := domain.ParseUserID(input.UserID)
		if err != nil || user.IsZero() {
			return nil, domain.InvalidInput("invalid user id")
		}
		if add {
			return &struct{}{}, store.AddTeamMember(ctx, team, user, "manual")
		}
		return &struct{}{}, store.RemoveTeamMember(ctx, team, user)
	}
}

func mapTeam(t domain.Team) api.Team {
	return api.Team{Capabilities: t.Capabilities, ID: t.ID.String(), Name: t.Name, Description: t.Description, Role: string(t.Role),
		ExternalGroups: append([]string{}, t.ExternalGroups...), MemberCount: t.MemberCount, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

func listLDAPProviders(ctx context.Context, store spi.LDAPStore, _ *struct{}) (*rbacResponse[api.LDAPProviderList], error) {
	if store == nil {
		return nil, domain.InvalidState("LDAP provider store unavailable")
	}
	providers, err := store.ListLDAPProviders(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]api.LDAPProvider, 0, len(providers))
	for _, provider := range providers {
		items = append(items, mapLDAPProvider(provider))
	}
	return &rbacResponse[api.LDAPProviderList]{Body: api.LDAPProviderList{Items: items, Total: len(items)}}, nil
}

func upsertLDAPProvider(ctx context.Context, store spi.LDAPStore, input *struct{ Body api.UpsertLDAPProviderRequest }) (*rbacResponse[api.LDAPProvider], error) {
	if store == nil {
		return nil, domain.InvalidState("LDAP provider store unavailable")
	}
	in := input.Body
	if len(in.BindPassword) > 8192 {
		return nil, domain.InvalidInput("LDAP bind password exceeds the size limit")
	}
	p := domain.LDAPProvider{
		Name: strings.TrimSpace(in.Name), URL: strings.TrimSpace(in.URL), StartTLS: in.StartTLS,
		InsecureSkipVerify: in.InsecureSkipVerify, BindDN: strings.TrimSpace(in.BindDN), BindPassword: in.BindPassword,
		UserBaseDN: strings.TrimSpace(in.UserBaseDN), UserFilter: orDefault(in.UserFilter, ldapclient.DefaultUserFilter),
		UsernameAttr: orDefault(in.UsernameAttr, "uid"), DisplayNameAttr: orDefault(in.DisplayNameAttr, "cn"), EmailAttr: orDefault(in.EmailAttr, "mail"),
		GroupBaseDN: strings.TrimSpace(in.GroupBaseDN), GroupFilter: orDefault(in.GroupFilter, ldapclient.DefaultGroupFilter),
		GroupNameAttr: orDefault(in.GroupNameAttr, "cn"), DefaultRole: domain.Role(orDefault(in.DefaultRole, string(domain.RoleMember))),
		AdminGroups: in.AdminGroups, Enabled: in.Enabled == nil || *in.Enabled,
	}
	if p.Name == "" {
		return nil, domain.InvalidInput("LDAP provider name is required")
	}
	if err := auth.ValidateLDAPProvider(p); err != nil {
		return nil, err
	}
	out, err := store.UpsertLDAPProvider(ctx, p)
	if err != nil {
		return nil, err
	}
	return &rbacResponse[api.LDAPProvider]{Body: mapLDAPProvider(out)}, nil
}

func deleteLDAPProvider(ctx context.Context, store spi.LDAPStore, input *ldapPath) (*struct{}, error) {
	if store == nil {
		return nil, domain.InvalidState("LDAP provider store unavailable")
	}
	id, err := input.parse()
	if err != nil {
		return nil, err
	}
	return &struct{}{}, store.DeleteLDAPProvider(ctx, id)
}

func testLDAPProvider(ctx context.Context, svc *auth.LDAPService, input *ldapPath) (*rbacResponse[api.LDAPTestResponse], error) {
	if svc == nil {
		return nil, domain.InvalidState("LDAP authentication unavailable")
	}
	id, err := input.parse()
	if err != nil {
		return nil, err
	}
	elapsed, err := svc.TestProvider(ctx, id)
	if err != nil {
		return nil, err
	}
	return &rbacResponse[api.LDAPTestResponse]{Body: api.LDAPTestResponse{Success: true, LatencyMS: elapsed.Milliseconds()}}, nil
}

func mapLDAPProvider(p domain.LDAPProvider) api.LDAPProvider {
	return api.LDAPProvider{
		ID: p.ID.String(), Name: p.Name, URL: publicConfigURL(p.URL), StartTLS: p.StartTLS, InsecureSkipVerify: p.InsecureSkipVerify,
		BindDN: p.BindDN, HasBindPassword: p.BindPassword != "", UserBaseDN: p.UserBaseDN, UserFilter: p.UserFilter,
		UsernameAttr: p.UsernameAttr, DisplayNameAttr: p.DisplayNameAttr, EmailAttr: p.EmailAttr, GroupBaseDN: p.GroupBaseDN,
		GroupFilter: p.GroupFilter, GroupNameAttr: p.GroupNameAttr, DefaultRole: string(p.DefaultRole), AdminGroups: append([]string{}, p.AdminGroups...),
		Enabled: p.Enabled, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func orDefault(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

func validateCapabilities(caps []string) error {
	seen := map[string]bool{}
	for _, c := range caps {
		if seen[c] || !slices.Contains(domain.PlatformCapabilities(), c) {
			return domain.InvalidInput("unknown or duplicate capability: " + c)
		}
		seen[c] = true
	}
	return nil
}

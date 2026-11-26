package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ccsert/arka/pkg/api"
)

const teamsPath = "/api/v1/teams"
const ldapPath = "/api/v1/auth/ldap/providers"

func (c *Client) ListTeams(ctx context.Context) (api.TeamList, error) {
	var out api.TeamList
	err := c.doJSON(ctx, http.MethodGet, teamsPath, nil, &out)
	return out, err
}

func (c *Client) CreateTeam(ctx context.Context, in api.CreateTeamRequest) (api.Team, error) {
	var out api.Team
	err := c.doJSON(ctx, http.MethodPost, teamsPath, in, &out)
	return out, err
}

func (c *Client) GetTeam(ctx context.Context, id string) (api.TeamDetail, error) {
	var out api.TeamDetail
	err := c.doJSON(ctx, http.MethodGet, teamsPath+"/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) UpdateTeam(ctx context.Context, id string, in api.UpdateTeamRequest) (api.Team, error) {
	var out api.Team
	err := c.doJSON(ctx, http.MethodPatch, teamsPath+"/"+url.PathEscape(id), in, &out)
	return out, err
}

func (c *Client) DeleteTeam(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, teamsPath+"/"+url.PathEscape(id), nil, nil)
}

func (c *Client) AddTeamMember(ctx context.Context, teamID, userID string) error {
	return c.teamMembership(ctx, http.MethodPut, teamID, userID)
}

func (c *Client) RemoveTeamMember(ctx context.Context, teamID, userID string) error {
	return c.teamMembership(ctx, http.MethodDelete, teamID, userID)
}

func (c *Client) teamMembership(ctx context.Context, method, teamID, userID string) error {
	return c.doJSON(ctx, method, teamsPath+"/"+url.PathEscape(teamID)+"/members/"+url.PathEscape(userID), nil, nil)
}

func (c *Client) ListLDAPProviders(ctx context.Context) (api.LDAPProviderList, error) {
	var out api.LDAPProviderList
	err := c.doJSON(ctx, http.MethodGet, ldapPath, nil, &out)
	return out, err
}

func (c *Client) UpsertLDAPProvider(ctx context.Context, in api.UpsertLDAPProviderRequest) (api.LDAPProvider, error) {
	var out api.LDAPProvider
	err := c.doJSON(ctx, http.MethodPost, ldapPath, in, &out)
	return out, err
}

func (c *Client) DeleteLDAPProvider(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, ldapPath+"/"+url.PathEscape(id), nil, nil)
}

func (c *Client) TestLDAPProvider(ctx context.Context, id string) (api.LDAPTestResponse, error) {
	var out api.LDAPTestResponse
	err := c.doJSON(ctx, http.MethodPost, ldapPath+"/"+url.PathEscape(id)+"/test", nil, &out)
	return out, err
}

func repositoryGrantsPath(repoID string) string {
	return "/api/v1/repositories/" + url.PathEscape(repoID) + "/grants"
}

func (c *Client) ListRepositoryGrants(ctx context.Context, repoID string) (api.GrantList, error) {
	var out api.GrantList
	err := c.doJSON(ctx, http.MethodGet, repositoryGrantsPath(repoID), nil, &out)
	return out, err
}

func (c *Client) UpsertRepositoryGrant(ctx context.Context, repoID string, in api.UpsertGrantRequest) (api.Grant, error) {
	var out api.Grant
	err := c.doJSON(ctx, http.MethodPut, repositoryGrantsPath(repoID), in, &out)
	return out, err
}

func (c *Client) DeleteRepositoryGrant(ctx context.Context, repoID, grantID string) error {
	return c.doJSON(ctx, http.MethodDelete, repositoryGrantsPath(repoID)+"/"+url.PathEscape(grantID), nil, nil)
}

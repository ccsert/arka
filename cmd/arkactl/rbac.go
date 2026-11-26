package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func teamsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "teams", Short: "Manage organization teams and memberships"}
	cmd.AddCommand(
		rbacCommand("list", 0, func(ctx context.Context, c *client.Client, _ []string) (api.TeamList, error) {
			return c.ListTeams(ctx)
		}),
		rbacCommand("get TEAM_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.TeamDetail, error) {
			return c.GetTeam(ctx, args[0])
		}),
		rbacCommand("create FILE", 1, func(ctx context.Context, c *client.Client, args []string) (api.Team, error) {
			in, err := readRBACInput[api.CreateTeamRequest](args[0])
			if err != nil {
				return api.Team{}, err
			}
			return c.CreateTeam(ctx, in)
		}),
		rbacCommand("update TEAM_ID FILE", 2, func(ctx context.Context, c *client.Client, args []string) (api.Team, error) {
			in, err := readRBACInput[api.UpdateTeamRequest](args[1])
			if err != nil {
				return api.Team{}, err
			}
			return c.UpdateTeam(ctx, args[0], in)
		}),
		rbacDelete("delete TEAM_ID", 1, func(ctx context.Context, c *client.Client, args []string) error {
			return c.DeleteTeam(ctx, args[0])
		}),
		rbacDelete("add-member TEAM_ID USER_ID", 2, func(ctx context.Context, c *client.Client, args []string) error {
			return c.AddTeamMember(ctx, args[0], args[1])
		}),
		rbacDelete("remove-member TEAM_ID USER_ID", 2, func(ctx context.Context, c *client.Client, args []string) error {
			return c.RemoveTeamMember(ctx, args[0], args[1])
		}),
	)
	return cmd
}

func ldapCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "ldap", Short: "Manage LDAP authentication providers"}
	cmd.AddCommand(
		rbacCommand("list", 0, func(ctx context.Context, c *client.Client, _ []string) (api.LDAPProviderList, error) {
			return c.ListLDAPProviders(ctx)
		}),
		rbacCommand("upsert FILE", 1, func(ctx context.Context, c *client.Client, args []string) (api.LDAPProvider, error) {
			in, err := readRBACInput[api.UpsertLDAPProviderRequest](args[0])
			if err != nil {
				return api.LDAPProvider{}, err
			}
			return c.UpsertLDAPProvider(ctx, in)
		}),
		rbacCommand("test PROVIDER_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.LDAPTestResponse, error) {
			return c.TestLDAPProvider(ctx, args[0])
		}),
		rbacDelete("delete PROVIDER_ID", 1, func(ctx context.Context, c *client.Client, args []string) error {
			return c.DeleteLDAPProvider(ctx, args[0])
		}),
	)
	return cmd
}

func grantsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "grants", Short: "Manage repository grants"}
	var grant api.UpsertGrantRequest
	upsert := rbacCommand("upsert REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.Grant, error) {
		return c.UpsertRepositoryGrant(ctx, args[0], grant)
	})
	upsert.Flags().StringVar(&grant.UserID, "user-id", "", "User receiving the grant")
	upsert.Flags().StringVar(&grant.TeamID, "team-id", "", "Team receiving the grant")
	upsert.Flags().StringVar(&grant.Permission, "permission", "", "read, write, or admin")
	upsert.Flags().StringVar(&grant.PathPrefix, "path-prefix", "", "Limit the grant to a path or coordinate prefix")
	upsert.MarkFlagsMutuallyExclusive("user-id", "team-id")
	upsert.MarkFlagsOneRequired("user-id", "team-id")
	_ = upsert.MarkFlagRequired("permission")
	cmd.AddCommand(
		rbacCommand("list REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.GrantList, error) {
			return c.ListRepositoryGrants(ctx, args[0])
		}),
		upsert,
		rbacDelete("delete REPO_ID GRANT_ID", 2, func(ctx context.Context, c *client.Client, args []string) error {
			return c.DeleteRepositoryGrant(ctx, args[0], args[1])
		}),
	)
	return cmd
}

func readRBACInput[T any](file string) (T, error) {
	var in T
	body, err := os.ReadFile(file)
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return in, fmt.Errorf("invalid JSON input: %w", err)
	}
	return in, nil
}

func rbacCommand[T any](use string, argc int, handle func(context.Context, *client.Client, []string) (T, error)) *cobra.Command {
	return &cobra.Command{Use: use, Args: cobra.ExactArgs(argc), RunE: func(cmd *cobra.Command, args []string) error {
		out, err := handle(cmd.Context(), loadClient(), args)
		if err != nil {
			return err
		}
		if flagJSON {
			return printJSON(out)
		}
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		switch value := any(out).(type) {
		case api.TeamList:
			fmt.Fprintln(w, "ID\tNAME\tROLE\tMEMBERS")
			for _, item := range value.Items {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", item.ID, item.Name, item.Role, item.MemberCount)
			}
		case api.LDAPProviderList:
			fmt.Fprintln(w, "ID\tNAME\tURL\tENABLED")
			for _, item := range value.Items {
				fmt.Fprintf(w, "%s\t%s\t%s\t%t\n", item.ID, item.Name, item.URL, item.Enabled)
			}
		case api.GrantList:
			fmt.Fprintln(w, "ID\tSUBJECT\tPERMISSION\tPATH PREFIX")
			for _, item := range value.Items {
				subject := "user/" + item.UserID
				if item.TeamID != "" {
					subject = "team/" + item.TeamID
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", item.ID, subject, item.Permission, strings.TrimSpace(item.PathPrefix))
			}
		default:
			return printJSON(out)
		}
		return w.Flush()
	}}
}

func rbacDelete(use string, argc int, handle func(context.Context, *client.Client, []string) error) *cobra.Command {
	return &cobra.Command{Use: use, Args: cobra.ExactArgs(argc), RunE: func(cmd *cobra.Command, args []string) error {
		if err := handle(cmd.Context(), loadClient(), args); err != nil {
			return err
		}
		if flagJSON {
			return printJSON(struct {
				Success bool `json:"success"`
			}{true})
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "Done")
		return err
	}}
}

package cli

import (
	"fmt"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) auth() *cobra.Command {
	logout := &cobra.Command{
		Use: "logout", Short: "Remove saved credentials for the selected profile", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			name := cfg.selected(o.profile)
			profile := cfg.Profiles[name]
			if profile.Token != "" {
				profile.Token = ""
				cfg.Profiles[name] = profile
				if err := cfg.save(); err != nil {
					return err
				}
			}
			return o.done(cmd, "Logged out of "+name)
		},
	}
	return group("auth", "Manage operator authentication", o.login(), o.operation("whoami", "getCurrentPrincipal"), o.operation("change-password", "changeMyPassword"), logout, o.workloadOIDCProviders(), o.exchangeOIDC())
}

func (o *options) login() *cobra.Command {
	var in api.LoginRequest
	cmd := &cobra.Command{
		Use: "login", Short: "Authenticate and save credentials to the selected profile", Args: cobra.NoArgs,
		Annotations: map[string]string{OperationAnnotation: "login"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			c.Token = ""
			out, err := c.Login(cmd.Context(), in)
			if err != nil {
				return err
			}
			cfg, err := readConfig()
			if err != nil {
				return err
			}
			cfg.Profiles[cfg.selected(o.profile)] = credentials{URL: c.BaseURL, Token: out.Token}
			if err := cfg.save(); err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd, out)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Logged in as %s (%s) on %s\n", out.User.Username, out.User.Role, c.BaseURL)
			return err
		},
	}
	cmd.Flags().StringVarP(&in.Username, "username", "u", "admin", "Username")
	cmd.Flags().StringVarP(&in.Password, "password", "p", "", "Password")
	_ = cmd.MarkFlagRequired("password")
	return cmd
}

func (o *options) users() *cobra.Command {
	var in api.CreateUserRequest
	create := o.operationWithBody("create", "createUser", "", func(_ *cobra.Command, _ []string) (any, error) {
		if in.Username == "" || in.Password == "" {
			return nil, fmt.Errorf("provide --username and --password or a JSON body")
		}
		return in, nil
	})
	create.Flags().StringVar(&in.Username, "username", "", "New username")
	create.Flags().StringVar(&in.Password, "password", "", "New password")
	create.Flags().StringVar(&in.Role, "role", "member", "Account role")
	create.Flags().StringVar(&in.DisplayName, "display-name", "", "Display name")
	create.Flags().StringVar(&in.Email, "email", "", "Email address")
	return group("users", "Manage users", o.operation("list", "listUsers"), create, o.operation("update", "updateUser"))
}

func (o *options) tokens() *cobra.Command {
	var in api.CreateAPITokenRequest
	create := o.operationWithBody("create", "createMyToken", "", func(_ *cobra.Command, _ []string) (any, error) {
		if in.Name == "" {
			return nil, fmt.Errorf("provide --name or a JSON body")
		}
		return in, nil
	})
	create.Flags().StringVar(&in.Name, "name", "", "Token name")
	create.Flags().StringSliceVar(&in.Scopes, "scope", nil, "Token scopes")
	create.Flags().IntVar(&in.ExpiresInDays, "expires-in-days", 0, "Token lifetime in days")
	return group("tokens", "Manage API tokens", o.operation("list", "listMyTokens"), create, o.operation("revoke", "revokeToken"))
}

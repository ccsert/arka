package cli

import (
	"fmt"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) teams() *cobra.Command {
	return group("teams", "Manage teams and memberships", o.operation("list", "listTeams"),
		o.operation("get", "getTeam"), o.operation("create", "createTeam"), o.operation("update", "updateTeam"),
		o.operation("delete", "deleteTeam"), o.operation("add-member", "addTeamMember"), o.operation("remove-member", "removeTeamMember"))
}

func (o *options) ldap() *cobra.Command {
	return group("ldap", "Manage LDAP providers", o.operation("list", "listLDAPProviders"),
		o.operation("upsert", "upsertLDAPProvider"), o.operation("delete", "deleteLDAPProvider"), o.operation("test", "testLDAPProvider"))
}

func (o *options) oidc() *cobra.Command {
	return group("oidc", "Manage OIDC providers", o.operation("list", "listOIDCProviders"),
		o.operation("upsert", "upsertOIDCProvider"), o.operation("delete", "deleteOIDCProvider"))
}

func (o *options) grants() *cobra.Command {
	var in api.UpsertGrantRequest
	upsert := o.operationWithBody("upsert", "upsertRepositoryGrant", "", func(_ *cobra.Command, _ []string) (any, error) {
		if (in.UserID == "") == (in.TeamID == "") || in.Permission == "" {
			return nil, fmt.Errorf("provide --permission and one of --user-id or --team-id, or a JSON body")
		}
		return in, nil
	})
	upsert.Flags().StringVar(&in.UserID, "user-id", "", "User receiving the grant")
	upsert.Flags().StringVar(&in.TeamID, "team-id", "", "Team receiving the grant")
	upsert.Flags().StringVar(&in.Permission, "permission", "", "Permission (read, write, or admin)")
	upsert.Flags().StringVar(&in.PathPrefix, "path-prefix", "", "Restrict the grant to a path or coordinate prefix")
	upsert.MarkFlagsMutuallyExclusive("user-id", "team-id")
	return group("grants", "Manage repository grants", o.operation("list", "listRepositoryGrants"),
		upsert, o.operation("delete", "deleteRepositoryGrant"))
}

func (o *options) security() *cobra.Command {
	upsert := o.operation("upsert", "upsertAssetSBOM")
	upsert.Aliases = []string{"put"}
	publicKey := o.operation("public-key", "getSigningPublicKey")
	publicKey.Aliases = []string{"public"}
	return group("security", "Manage supply-chain security",
		o.licenseCommands(),
		group("scanner", "Inspect the external scanner", o.operation("status", "getScannerStatus")),
		group("policy", "Manage repository security policy", o.operation("get", "getRepositorySecurityPolicy"),
			o.operation("set", "upsertRepositorySecurityPolicy")),
		group("scans", "Manage vulnerability scans", o.operation("list", "listRepositoryScans"),
			o.operation("get", "getVulnerabilityScan"), o.operation("trigger", "triggerRepositoryScan")),
		group("allowlists", "Manage quarantine exceptions", o.operation("list", "listQuarantineAllowlists"),
			o.operation("create", "createQuarantineAllowlist"), o.operation("delete", "deleteQuarantineAllowlist")),
		group("sboms", "Manage asset SBOMs", o.operation("list", "listRepositorySBOMs"),
			o.operation("get", "getAssetSBOM"), upsert, o.operation("delete", "deleteAssetSBOM")),
		group("signatures", "Manage asset signatures", o.operation("list", "listAssetSignatures"),
			o.operation("attach", "attachAssetSignature"), o.operation("delete", "deleteAssetSignature")),
		group("signing-keys", "Manage signing keys", o.operation("list", "listSigningKeys"),
			o.operation("generate", "generateSigningKey"), o.operation("activate", "activateSigningKey"),
			publicKey, o.operation("delete", "deleteSigningKey")),
	)
}

func (o *options) webhooks() *cobra.Command {
	var in api.CreateWebhookRequest
	create := o.operationWithBody("create", "createWebhook", "", func(_ *cobra.Command, _ []string) (any, error) {
		if in.Name == "" || in.URL == "" {
			return nil, fmt.Errorf("provide --name and --target-url or a JSON body")
		}
		return in, nil
	})
	create.Flags().StringVar(&in.Name, "name", "", "Webhook name")
	create.Flags().StringVar(&in.URL, "target-url", "", "Callback URL")
	create.Flags().StringVar(&in.Secret, "secret", "", "HMAC signing secret")
	create.Flags().StringSliceVar(&in.Events, "event", []string{"*"}, "Event actions to subscribe to")
	cmd := group("webhook", "Manage domain event webhooks", o.operation("list", "listWebhooks"), create,
		o.operation("delete", "deleteWebhook"), o.operation("deliveries", "listWebhookDeliveries"),
		o.operation("replay", "replayWebhookDelivery"))
	cmd.Aliases = []string{"webhooks"}
	return cmd
}

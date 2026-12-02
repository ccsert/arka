package cli

import (
	"fmt"
	"strings"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

type webhookFlags struct {
	name, url, secret                                                   string
	events, repositories, formats, headers                              []string
	enabled, clearSecret, clearRepositories, clearFormats, clearHeaders bool
}

func (f *webhookFlags) bind(cmd *cobra.Command, update bool) {
	flags := cmd.Flags()
	flags.StringVar(&f.name, "name", "", "Webhook name")
	flags.StringVar(&f.url, "target-url", "", "Callback URL")
	flags.StringVar(&f.secret, "secret", "", "HMAC signing secret")
	flags.BoolVar(&f.enabled, "enabled", true, "Enable the webhook")
	var events []string
	if !update {
		events = []string{"*"}
	}
	flags.StringSliceVar(&f.events, "event", events, "Event action or pattern (repeatable)")
	flags.StringArrayVar(&f.repositories, "repo-id", nil, "Repository UUID filter (repeatable)")
	flags.StringArrayVar(&f.formats, "format", nil, "Format filter (repeatable)")
	flags.StringArrayVar(&f.headers, "header", nil, "Custom HTTP header as Key=Value (repeatable)")
	if update {
		flags.BoolVar(&f.clearSecret, "clear-secret", false, "Remove the signing secret")
		flags.BoolVar(&f.clearRepositories, "clear-repos", false, "Remove all repository filters")
		flags.BoolVar(&f.clearFormats, "clear-formats", false, "Remove all format filters")
		flags.BoolVar(&f.clearHeaders, "clear-headers", false, "Remove all custom headers")
	}
}

func webhookHeaders(values []string) (map[string]string, error) {
	headers := make(map[string]string, len(values))
	seen := make(map[string]bool, len(values))
	for _, entry := range values {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("--header expects Key=Value")
		}
		lower := strings.ToLower(key)
		if seen[lower] {
			return nil, fmt.Errorf("duplicate --header name")
		}
		seen[lower] = true
		headers[key] = value
	}
	return headers, nil
}

func (f *webhookFlags) create(cmd *cobra.Command, _ []string) (any, error) {
	if f.name == "" || f.url == "" {
		return nil, fmt.Errorf("provide --name and --target-url or a JSON body")
	}
	headers, err := webhookHeaders(f.headers)
	if err != nil {
		return nil, err
	}
	in := api.CreateWebhookRequest{
		Name: f.name, URL: f.url, Secret: f.secret, Events: f.events,
		RepositoryIDs: f.repositories, Formats: f.formats, Headers: headers,
	}
	if cmd.Flags().Changed("enabled") {
		in.Enabled = &f.enabled
	}
	return in, nil
}

func (f *webhookFlags) update(cmd *cobra.Command, _ []string) (any, error) {
	flags := cmd.Flags()
	if f.clearSecret && flags.Changed("secret") || f.clearHeaders && flags.Changed("header") ||
		f.clearRepositories && flags.Changed("repo-id") || f.clearFormats && flags.Changed("format") {
		return nil, fmt.Errorf("provide either a replacement or the corresponding clear flag")
	}
	in := api.UpdateWebhookRequest{ClearSecret: f.clearSecret, ClearHeaders: f.clearHeaders}
	if flags.Changed("name") {
		in.Name = &f.name
	}
	if flags.Changed("target-url") {
		in.URL = &f.url
	}
	if flags.Changed("enabled") {
		in.Enabled = &f.enabled
	}
	if flags.Changed("secret") {
		in.Secret = &f.secret
	}
	if flags.Changed("event") {
		in.Events = &f.events
	}
	if flags.Changed("repo-id") || f.clearRepositories {
		in.RepositoryIDs = new(append([]string{}, f.repositories...))
	}
	if flags.Changed("format") || f.clearFormats {
		in.Formats = new(append([]string{}, f.formats...))
	}
	if flags.Changed("header") {
		headers, err := webhookHeaders(f.headers)
		if err != nil {
			return nil, err
		}
		in.Headers = &headers
	}
	return in, nil
}

func (o *options) webhooks() *cobra.Command {
	var add, patch webhookFlags
	create := o.operationWithBody("create", "createWebhook", "", add.create)
	update := o.operationWithBody("update", "updateWebhook", "", patch.update)
	add.bind(create, false)
	patch.bind(update, true)
	cmd := group("webhook", "Manage domain event webhooks",
		o.operation("list", "listWebhooks"), o.operation("get", "getWebhook"),
		o.operation("events", "listWebhookEvents"), create, update,
		o.operation("delete", "deleteWebhook"), o.operation("test", "testWebhook"),
		o.operation("deliveries", "listWebhookDeliveries"), o.operation("replay", "replayWebhookDelivery"))
	cmd.Aliases = []string{"webhooks"}
	return cmd
}

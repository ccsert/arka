package cli

import (
	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) routingCommands() *cobra.Command {
	rule := func(name, id string) *cobra.Command {
		var in api.RoutingRuleInput
		cmd := o.operationWithBody(name, id, "", func(*cobra.Command, []string) (any, error) { return in, nil })
		cmd.Flags().StringVar(&in.Name, "name", "", "Rule name")
		cmd.Flags().StringVar(&in.Description, "description", "", "Rule description")
		cmd.Flags().StringVar(&in.Mode, "mode", "", "allow or block")
		cmd.Flags().StringArrayVar(&in.Matchers, "matcher", nil, "Full-path RE2 expression (repeatable)")
		return cmd
	}
	var trial api.RoutingRuleTestRequest
	test := o.operationWithBody("test", "testRoutingRule", "", func(*cobra.Command, []string) (any, error) { return trial, nil })
	test.Flags().StringVar(&trial.RuleID, "rule-id", "", "Saved rule ID")
	test.Flags().StringVar(&trial.Path, "path", "", "Repository-relative path")
	return group("routing-rules", "Manage proxy routing rules", o.operation("list", "listRoutingRules"), o.operation("get", "getRoutingRule"),
		rule("create", "createRoutingRule"), rule("update", "updateRoutingRule"), o.operation("delete", "deleteRoutingRule"), test)
}
func (o *options) outboundProxyCommands() *cobra.Command {
	var in api.UpdateOutboundProxyRequest
	var clear bool
	set := o.operationWithBody("set", "updateOutboundProxy", "", func(*cobra.Command, []string) (any, error) {
		if clear {
			in.Password = new(string)
		}
		return in, nil
	})
	set.Flags().StringVar(&in.URL, "proxy-url", "", "System proxy address")
	set.Flags().StringVar(&in.Username, "username", "", "Proxy username")
	set.Flags().BoolVar(&clear, "clear-password", false, "Remove saved password")
	set.Flags().StringArrayVar(&in.BypassHosts, "bypass-host", nil, "Host to bypass (repeatable)")
	return group("outbound-proxy", "Manage the system outbound proxy", o.operation("get", "getOutboundProxy"), set)
}

func (o *options) selectorCommands() *cobra.Command {
	edit := func(name, id string) *cobra.Command {
		var in api.ContentSelectorInput
		cmd := o.operationWithBody(name, id, "", func(*cobra.Command, []string) (any, error) { return in, nil })
		cmd.Flags().StringVar(&in.Name, "name", "", "Selector name")
		cmd.Flags().StringVar(&in.Description, "description", "", "Selector description")
		cmd.Flags().StringVar(&in.Expression, "expression", "", "Portable CSEL expression")
		return cmd
	}
	var trial api.SelectorPreviewRequest
	preview := o.operationWithBody("preview", "previewContentSelector", "", func(*cobra.Command, []string) (any, error) { return trial, nil })
	preview.Flags().StringVar(&trial.RepositoryID, "repository-id", "", "Stored assets to inspect")
	preview.Flags().StringVar(&trial.Expression, "expression", "", "Draft Portable CSEL expression")
	preview.Flags().StringVar(&trial.SelectorID, "selector-id", "", "Saved selector ID")
	return group("content-selectors", "Manage Portable CSEL content selectors", o.operation("list", "listContentSelectors"), o.operation("get", "getContentSelector"),
		edit("create", "createContentSelector"), edit("update", "updateContentSelector"), o.operation("delete", "deleteContentSelector"), preview)
}

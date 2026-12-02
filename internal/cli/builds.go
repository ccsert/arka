package cli

import "github.com/spf13/cobra"

func (o *options) properties() *cobra.Command {
	return group("properties", "Manage custom artifact properties",
		o.operation("get", "getAssetProperties"),
		o.operation("set", "setAssetProperties"),
		o.operation("delete", "deleteAssetProperty"))
}

func (o *options) builds() *cobra.Command {
	return group("builds", "Record and promote builds",
		o.operation("list", "listBuilds"),
		o.operation("get", "getBuild"),
		o.operation("create", "createBuild"),
		o.operation("delete", "deleteBuild"),
		o.operation("promote", "promoteBuild"))
}

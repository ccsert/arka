package cli

import (
	"bytes"
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

func (o *options) completion() *cobra.Command {
	parent := group("completion", "Generate shell completion scripts")
	generators := []struct {
		shell    string
		generate func(*cobra.Command, io.Writer, bool) error
	}{
		{"bash", (*cobra.Command).GenBashCompletionV2},
		{"zsh", func(root *cobra.Command, dst io.Writer, descriptions bool) error {
			if descriptions {
				return root.GenZshCompletion(dst)
			}
			return root.GenZshCompletionNoDesc(dst)
		}},
		{"fish", (*cobra.Command).GenFishCompletion},
		{"powershell", func(root *cobra.Command, dst io.Writer, descriptions bool) error {
			if descriptions {
				return root.GenPowerShellCompletionWithDesc(dst)
			}
			return root.GenPowerShellCompletion(dst)
		}},
	}
	for _, generator := range generators {
		var noDescriptions bool
		cmd := &cobra.Command{
			Use: generator.shell, Short: fmt.Sprintf("Generate the %s completion script", generator.shell),
			Args: cobra.NoArgs, ValidArgsFunction: cobra.NoFileCompletions,
			RunE: func(cmd *cobra.Command, _ []string) error {
				if !o.json {
					return generator.generate(cmd.Root(), cmd.OutOrStdout(), !noDescriptions)
				}
				var script bytes.Buffer
				if err := generator.generate(cmd.Root(), &script, !noDescriptions); err != nil {
					return err
				}
				return printJSON(cmd, map[string]string{"shell": generator.shell, "script": script.String()})
			},
		}
		cmd.Flags().BoolVar(&noDescriptions, "no-descriptions", false, "Disable completion descriptions")
		parent.AddCommand(cmd)
	}
	return parent
}

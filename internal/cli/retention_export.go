package cli

import (
	"encoding/json"
	"fmt"

	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

// Stream one page at a time to stdout. Keep the JSON envelope open until all
// pages have been read so a failed export cannot look like a complete report.
func (o *options) exportPreview() *cobra.Command {
	return &cobra.Command{Use: "export-preview <job-id>", Short: "Stream all retention preview candidates as JSON Lines or a JSON collection", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			enc := json.NewEncoder(w)
			var total int64 = -1
			offset := 0
			for {
				page, err := c.ListRetentionPreviewItems(cmd.Context(), args[0], &client.ListRetentionPreviewItemsParams{Limit: new(500), Offset: &offset})
				if err != nil {
					return err
				}
				if total < 0 {
					total = page.Total
					if o.json {
						if _, err := fmt.Fprint(w, `{"items":[`); err != nil {
							return err
						}
					}
				}
				if page.Total != total || int64(len(page.Items)) != min(int64(500), total-int64(offset)) {
					return fmt.Errorf("incomplete retention preview page at %d", offset)
				}
				for _, item := range page.Items {
					if o.json && offset > 0 {
						if _, err := fmt.Fprint(w, ","); err != nil {
							return err
						}
					}
					if err := enc.Encode(item); err != nil {
						return err
					}
					offset++
				}
				if int64(offset) == total {
					break
				}
			}
			if o.json {
				_, err = fmt.Fprintf(w, `],"total":%d}`+"\n", total)
			}
			return err
		}}
}

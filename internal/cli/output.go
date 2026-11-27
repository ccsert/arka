package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

func printJSON(cmd *cobra.Command, value any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func (o *options) done(cmd *cobra.Command, message string) error {
	if o.json {
		return printJSON(cmd, struct {
			Success bool `json:"success"`
		}{true})
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), message)
	return err
}

func table(cmd *cobra.Command) *tabwriter.Writer {
	return tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
}

func printHuman(cmd *cobra.Command, raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return printJSON(cmd, raw)
	}
	w := table(cmd)
	if items, ok := fields["items"]; ok {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(items, &rows); err != nil {
			return printJSON(cmd, raw)
		}
		keys := make(map[string]bool)
		for _, row := range rows {
			for key := range row {
				keys[key] = true
			}
		}
		columns := orderedFields(keys)
		if len(columns) > 0 {
			fmt.Fprintln(w, strings.ToUpper(strings.Join(columns, "\t")))
			for _, row := range rows {
				cells := make([]string, 0, len(columns))
				for _, key := range columns {
					cells = append(cells, cell(row[key]))
				}
				fmt.Fprintln(w, strings.Join(cells, "\t"))
			}
		} else if len(rows) != 0 {
			return printJSON(cmd, raw)
		}
		fmt.Fprintf(w, "\n%d shown", len(rows))
		if total := fields["total"]; total != nil {
			fmt.Fprintf(w, " of %s", total)
		}
		fmt.Fprintln(w)
	} else {
		for _, key := range orderedFields(fields) {
			fmt.Fprintf(w, "%s\t%s\n", key, cell(fields[key]))
		}
	}
	return w.Flush()
}

func orderedFields[T any](fields map[string]T) []string {
	preferred := []string{"id", "name", "username", "path", "status", "type", "format"}
	keys := make([]string, 0, len(fields))
	for _, key := range preferred {
		if _, ok := fields[key]; ok {
			keys = append(keys, key)
		}
	}
	var rest []string
	for key := range fields {
		if !slices.Contains(preferred, key) {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

func cell(raw json.RawMessage) string {
	if raw == nil {
		return ""
	}
	var value string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &value) == nil {
		return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(value)
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) == nil {
		return compact.String()
	}
	return string(raw)
}

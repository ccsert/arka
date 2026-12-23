package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"unicode"

	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func (o *options) apiCommands() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List OpenAPI operations", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if o.json {
				return printJSON(cmd, client.Operations)
			}
			w := table(cmd)
			fmt.Fprintln(w, "OPERATION\tMETHOD\tPATH\tSUMMARY")
			for _, op := range client.Operations {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", op.OperationID, op.Method, op.Path, op.Summary)
			}
			return w.Flush()
		},
	}
	var params, queries []string
	var data string
	call := &cobra.Command{
		Use: "call <operationId>", Short: "Call an operation from the OpenAPI catalog", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := make(map[string]string)
			query := make(url.Values)
			for _, pair := range params {
				key, value, err := splitPair(pair)
				if err != nil {
					return err
				}
				if _, exists := path[key]; exists {
					return fmt.Errorf("duplicate path parameter %q", key)
				}
				path[key] = value
			}
			for _, pair := range queries {
				key, value, err := splitPair(pair)
				if err != nil {
					return err
				}
				query.Add(key, value)
			}
			var body io.Reader
			if cmd.Flags().Changed("data") {
				raw, err := readPayload(data, false)
				if err != nil {
					return err
				}
				body = bytes.NewReader(raw)
			}
			return o.send(cmd, args[0], path, query, body)
		},
	}
	call.Flags().StringArrayVar(&params, "param", nil, "Path parameter key=value (repeatable)")
	call.Flags().StringArrayVar(&queries, "query", nil, "Query parameter key=value (repeatable)")
	call.Flags().StringVar(&data, "data", "", "JSON request body or @file")
	return group("api", "Inspect and call OpenAPI operations", list, call)
}

func splitPair(pair string) (string, string, error) {
	key, value, ok := strings.Cut(pair, "=")
	if !ok || key == "" {
		return "", "", fmt.Errorf("expected a key=value argument")
	}
	return key, value, nil
}

func readPayload(source string, file bool) ([]byte, error) {
	raw := []byte(source)
	path, indirect := strings.CutPrefix(source, "@")
	if file || indirect {
		var err error
		raw, err = os.ReadFile(path)
		if err != nil {
			return nil, err
		}
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid JSON request body")
	}
	return raw, nil
}

type bodyBuilder func(*cobra.Command, []string) (any, error)

func (o *options) operation(name, id string) *cobra.Command {
	return o.operationWithBody(name, id, "", nil)
}

func (o *options) operationWithBody(name, id, legacyArg string, fallback bodyBuilder) *cobra.Command {
	var op client.OperationSpec
	for _, candidate := range client.Operations {
		if candidate.OperationID == id {
			op = candidate
			break
		}
	}
	cmd := &cobra.Command{
		Use: name, Short: op.Summary, Annotations: map[string]string{OperationAnnotation: id},
	}
	pathCount := len(op.PathParams)
	for _, p := range op.PathParams {
		cmd.Use += " <" + kebab(p.Name) + ">"
	}
	bindQueryFlags(cmd, op.QueryParams)
	if op.HasBody {
		cmd.Flags().String("data", "", "JSON request body or @file")
		switch {
		case legacyArg != "":
			cmd.Use += " [" + legacyArg + "]"
		default:
			cmd.Use += " [file]"
		}
	}
	maxArgs := pathCount
	if op.HasBody {
		maxArgs++
	}
	cmd.Args = cobra.RangeArgs(pathCount, maxArgs)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		path := make(map[string]string, pathCount)
		for i, p := range op.PathParams {
			path[p.Name] = args[i]
		}
		query := make(url.Values)
		for _, p := range op.QueryParams {
			flag := cmd.Flags().Lookup(kebab(p.Name))
			if !flag.Changed {
				continue
			}
			if p.Type == "array" {
				values, err := cmd.Flags().GetStringArray(flag.Name)
				if err != nil {
					return err
				}
				query[p.Name] = values
			} else {
				query.Set(p.Name, flag.Value.String())
			}
		}
		if (id == "runRepositoryRetention" || id == "enqueueJob") &&
			(cmd.Flags().Changed("data") || (legacyArg == "" && len(args) > pathCount)) &&
			(cmd.Flags().Changed("dry-run") || cmd.Flags().Changed("plan-id")) {
			return fmt.Errorf("do not combine a JSON body with --dry-run or --plan-id")
		}
		body, err := operationBody(cmd, op, args[pathCount:], legacyArg, fallback)
		if err != nil {
			return err
		}
		return o.send(cmd, id, path, query, body)
	}
	return cmd
}

func operationBody(cmd *cobra.Command, op client.OperationSpec, args []string, legacyArg string, fallback bodyBuilder) (io.Reader, error) {
	switch {
	case cmd.Flags().Changed("data"):
		if len(args) != 0 {
			return nil, fmt.Errorf("use --data or a positional argument")
		}
		source, _ := cmd.Flags().GetString("data")
		raw, err := readPayload(source, false)
		return bytes.NewReader(raw), err
	case legacyArg == "" && len(args) != 0:
		raw, err := readPayload(args[0], true)
		return bytes.NewReader(raw), err
	case fallback != nil:
		body, err := fallback(cmd, args)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(body)
		return bytes.NewReader(raw), err
	case op.BodyRequired:
		return nil, fmt.Errorf("provide a JSON body with --data or a file")
	default:
		return nil, nil
	}
}

func bindQueryFlags(cmd *cobra.Command, query []client.OperationParameter) {
	for _, p := range query {
		name, help := kebab(p.Name), firstNonempty(p.Description, "Set the "+p.Name+" query parameter")
		switch p.Type {
		case "array":
			cmd.Flags().StringArray(name, nil, help)
		case "integer":
			cmd.Flags().Int(name, 0, help)
		case "number":
			cmd.Flags().Float64(name, 0, help)
		case "boolean":
			cmd.Flags().Bool(name, false, help)
		default:
			cmd.Flags().String(name, "", help)
		}
		if p.Required {
			_ = cmd.MarkFlagRequired(name)
		}
	}
}

func kebab(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsUpper(r) {
			b.WriteByte('-')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func (o *options) send(cmd *cobra.Command, id string, path map[string]string, query url.Values, body io.Reader) error {
	c, err := o.newClient(cmd)
	if err != nil {
		return err
	}
	// Validate the wire body too. JSON files, --data and api call bypass
	// the command's flag builder and may target a pre-confirmation server.
	if id == "runRepositoryRetention" || id == "enqueueJob" {
		if body == nil {
			return fmt.Errorf("provide a JSON body for %s", id)
		}
		payload, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		if err := validateRetentionCall(id, payload); err != nil {
			return err
		}
		body = bytes.NewReader(payload)
	}
	raw, _, err := c.DoOperation(cmd.Context(), id, path, query, body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return o.done(cmd, "Done")
	}
	if o.json {
		return printJSON(cmd, raw)
	}
	return printHuman(cmd, raw)
}

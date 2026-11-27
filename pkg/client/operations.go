package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/ccsert/arka/pkg/api"
)

func copyOperations() []OperationSpec {
	result := slices.Clone(operations)
	for i := range result {
		result[i].Tags = slices.Clone(result[i].Tags)
		result[i].PathParams = slices.Clone(result[i].PathParams)
		result[i].QueryParams = slices.Clone(result[i].QueryParams)
	}
	return result
}

func findOperation(id string) (OperationSpec, bool) {
	index, found := slices.BinarySearchFunc(operations, id, func(op OperationSpec, id string) int {
		return strings.Compare(op.OperationID, id)
	})
	if !found {
		return OperationSpec{}, false
	}
	return operations[index], true
}

func unknownOperation(id string) error {
	return fmt.Errorf("unknown OpenAPI operation %q", id)
}

func (c *Client) doOperation(ctx context.Context, op OperationSpec, pathParams map[string]string, query url.Values, body io.Reader) (json.RawMessage, int, error) {
	path, err := operationURL(op, pathParams, query)
	if err != nil {
		return nil, 0, err
	}
	if op.BodyRequired && body == nil {
		return nil, 0, fmt.Errorf("%s requires a JSON request body", op.OperationID)
	}
	contentType := ""
	if body != nil {
		if !op.HasBody {
			return nil, 0, fmt.Errorf("%s does not accept a request body", op.OperationID)
		}
		contentType = "application/json"
	}
	resp, err := c.doRaw(ctx, op.Method, path, contentType, "application/json, application/problem+json", body)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var problem api.ProblemError
		if json.Unmarshal(raw, &problem) == nil && (problem.Detail != "" || problem.Code != "" || problem.Title != "") {
			problem.Status = resp.StatusCode
			return raw, resp.StatusCode, &APIError{problem}
		}
		return raw, resp.StatusCode, fmt.Errorf("HTTP %d from %s", resp.StatusCode, op.OperationID)
	}
	return raw, resp.StatusCode, nil
}

func operationURL(op OperationSpec, pathParams map[string]string, query url.Values) (string, error) {
	replacements := make([]string, 0, len(op.PathParams)*2)
	for _, p := range op.PathParams {
		value := pathParams[p.Name]
		if value == "" {
			return "", fmt.Errorf("%s requires path parameter %q", op.OperationID, p.Name)
		}
		replacements = append(replacements, "{"+p.Name+"}", url.PathEscape(value))
	}
	if len(pathParams) != len(op.PathParams) {
		return "", fmt.Errorf("%s received unexpected path parameters", op.OperationID)
	}
	for _, p := range op.QueryParams {
		if p.Required && query.Get(p.Name) == "" {
			return "", fmt.Errorf("%s requires query parameter %q", op.OperationID, p.Name)
		}
	}
	path := strings.NewReplacer(replacements...).Replace(op.Path)
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return path, nil
}

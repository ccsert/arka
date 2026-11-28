package core

import (
	"encoding/json"
	"maps"

	"github.com/ccsert/arka/internal/domain"
)

func mergeFormatConfig(existing, patch json.RawMessage) (json.RawMessage, error) {
	var current map[string]json.RawMessage
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &current); err != nil {
			return nil, domain.Internal("decode existing format configuration", err)
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(patch, &fields); err != nil {
		return nil, domain.InvalidInput("invalid format configuration patch")
	}
	if current == nil {
		current = make(map[string]json.RawMessage, len(fields))
	}
	maps.Copy(current, fields)
	return json.Marshal(current)
}

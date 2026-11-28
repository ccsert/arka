package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type GrypeDB struct {
	Schema string    `json:"schemaVersion"`
	Path   string    `json:"path"`
	Built  time.Time `json:"built"`
	Error  string    `json:"error"`
	Valid  *bool     `json:"valid"`
}

func (d GrypeDB) Version() string {
	if d.Schema == "" || d.Built.IsZero() || d.Error != "" || (d.Valid != nil && !*d.Valid) {
		return ""
	}
	return d.Schema + "/" + d.Built.UTC().Format(time.RFC3339Nano)
}

func DecodeGrype(raw []byte) ([]Finding, GrypeDB, error) {
	var result struct {
		Matches []struct {
			Vulnerability struct {
				ID, Severity, Description, DataSource string
				Fix                                   struct{ Versions []string }
			}
			Artifact struct{ Name, Version string }
		}
		Descriptor struct {
			DB json.RawMessage
		}
	}
	var db struct {
		GrypeDB
		Status *GrypeDB `json:"status"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, GrypeDB{}, fmt.Errorf("parse Grype findings: %w", err)
	}
	if result.Matches == nil {
		return nil, GrypeDB{}, errors.New("invalid Grype report")
	}
	if len(result.Descriptor.DB) > 0 {
		if err := json.Unmarshal(result.Descriptor.DB, &db); err != nil {
			return nil, GrypeDB{}, fmt.Errorf("parse Grype database status: %w", err)
		}
	}
	if db.Status != nil {
		db.GrypeDB = *db.Status
	}
	findings := make([]Finding, 0, len(result.Matches))
	for _, match := range result.Matches {
		v := match.Vulnerability
		if v.ID == "" {
			return nil, db.GrypeDB, errors.New("Grype vulnerability is missing its identifier")
		}
		findings = append(findings, Finding{ID: v.ID, Severity: v.Severity, Package: match.Artifact.Name, InstalledVersion: match.Artifact.Version,
			FixedVersion: strings.Join(v.Fix.Versions, ", "), Title: v.Description, URL: v.DataSource})
	}
	return findings, db.GrypeDB, nil
}

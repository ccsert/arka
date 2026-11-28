package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

type repositoryFormatFlags struct {
	file                     string
	depth, refresh, validity int
}

func (f *repositoryFormatFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.file, "format-config", "", "JSON file containing repository format settings")
	cmd.Flags().IntVar(&f.depth, "repodata-depth", 0, "YUM repodata depth (0–5)")
	cmd.Flags().IntVar(&f.refresh, "apt-signature-refresh-seconds", 0, "APT signing refresh interval (0 disables)")
	cmd.Flags().IntVar(&f.validity, "apt-signature-validity-seconds", 0, "APT Release validity (0 selects the default)")
}

func (f *repositoryFormatFlags) value(cmd *cobra.Command) (*api.RepositoryFormatConfig, error) {
	var cfg api.RepositoryFormatConfig
	if f.file != "" {
		raw, err := os.ReadFile(f.file)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("decode repository format configuration: %w", err)
		}
	}
	if v := changedFlag(cmd, "repodata-depth", &f.depth); v != nil {
		cfg.RepodataDepth = v
	}
	if v := changedFlag(cmd, "apt-signature-refresh-seconds", &f.refresh); v != nil {
		cfg.APTSignatureRefreshSeconds = v
	}
	if v := changedFlag(cmd, "apt-signature-validity-seconds", &f.validity); v != nil {
		cfg.APTSignatureValiditySeconds = v
	}
	if cfg == (api.RepositoryFormatConfig{}) {
		return nil, nil
	}
	return &cfg, nil
}

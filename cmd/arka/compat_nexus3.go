package main

import (
	nexus3compat "github.com/ccsert/arka/internal/compat/nexus3"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/pkg/api"
)

func configureNexus3Compatibility(cfg config.Config, kernel *core.Kernel, opts *httpapi.ServerOptions) {
	opts.CompatibilityPrefix = nexus3compat.Prefix
	if !cfg.Nexus3CompatEnabled {
		return
	}
	opts.CompatibilityHandler = nexus3compat.New(kernel, cfg.AuthSigningKey, cfg.MaxUploadBytes)
	opts.Nexus3CompatStatus.Enabled = true
	for _, route := range nexus3compat.Routes() {
		opts.Nexus3CompatStatus.Routes = append(opts.Nexus3CompatStatus.Routes, api.Nexus3CompatRoute{Method: route.Method, Path: route.Path})
	}
}

package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type brandingOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         api.SystemBranding
}

type brandingAuditDetail struct {
	ResourceName     string `json:"resourceName"`
	SiteName         string `json:"siteName"`
	Subtitle         string `json:"subtitle,omitempty"`
	LightLogoUpdated bool   `json:"lightLogoUpdated,omitempty"`
	DarkLogoUpdated  bool   `json:"darkLogoUpdated,omitempty"`
	LightLogoCleared bool   `json:"lightLogoCleared,omitempty"`
	DarkLogoCleared  bool   `json:"darkLogoCleared,omitempty"`
	ClientIP         string `json:"clientIp,omitempty"`
	AuthMethod       string `json:"authMethod,omitempty"`
}

func (s *Server) registerBrandingRoutes() {
	const path = "/api/v1/system/branding"

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getSystemBranding",
		Method:      http.MethodGet,
		Path:        path,
		Summary:     "Get effective instance branding (site name and optional dual-theme logos)",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*brandingOutput, error) {
		var b domain.SystemBranding
		if s.kernel != nil {
			store, err := s.kernel.SystemBrandingStore()
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			b, err = store.GetSystemBranding(ctx)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
		}
		return &brandingOutput{
			CacheControl: "no-cache",
			Body:         mapSystemBranding(b),
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "updateSystemBranding",
		Method:      http.MethodPut,
		Path:        path,
		Summary:     "Update instance site name, subtitle, or logos (admin only)",
		Tags:        []string{"System"},
	}, func(ctx context.Context, input *struct{ Body api.UpdateSystemBrandingRequest }) (*brandingOutput, error) {
		p := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(p); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.kernel == nil {
			return nil, toAPIError(ctx, domain.StorageError("system branding store unavailable", nil))
		}
		store, err := s.kernel.SystemBrandingStore()
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		current, err := store.GetSystemBranding(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}

		next := current
		b := input.Body
		if b.SiteName != nil {
			next.SiteName = *b.SiteName
		}
		if b.Subtitle != nil {
			next.Subtitle = *b.Subtitle
		}
		var lightUpdated, darkUpdated bool
		if b.ClearLightLogo {
			next.LightLogoDataURL = ""
		} else if b.LightLogoDataURL != nil {
			next.LightLogoDataURL = *b.LightLogoDataURL
			lightUpdated = *b.LightLogoDataURL != ""
		}
		if b.ClearDarkLogo {
			next.DarkLogoDataURL = ""
		} else if b.DarkLogoDataURL != nil {
			next.DarkLogoDataURL = *b.DarkLogoDataURL
			darkUpdated = *b.DarkLogoDataURL != ""
		}

		validated, err := core.ValidateSystemBranding(next)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		saved, err := store.PutSystemBranding(ctx, validated)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}

		s.recordAudit(ctx, p.Username, "system.branding.update", "system_branding", "global", "success", brandingAuditDetail{
			ResourceName:     saved.EffectiveSiteName(),
			SiteName:         saved.EffectiveSiteName(),
			Subtitle:         saved.Subtitle,
			LightLogoUpdated: lightUpdated,
			DarkLogoUpdated:  darkUpdated,
			LightLogoCleared: b.ClearLightLogo,
			DarkLogoCleared:  b.ClearDarkLogo,
			ClientIP:         auth.ClientIPFrom(ctx),
			AuthMethod:       p.AuthMethod,
		})

		return &brandingOutput{
			CacheControl: "no-cache",
			Body:         mapSystemBranding(saved),
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "resetSystemBranding",
		Method:      http.MethodDelete,
		Path:        path,
		Summary:     "Reset instance branding to built-in Arka defaults (admin only)",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*brandingOutput, error) {
		p := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(p); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.kernel == nil {
			return nil, toAPIError(ctx, domain.StorageError("system branding store unavailable", nil))
		}
		store, err := s.kernel.SystemBrandingStore()
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := store.DeleteSystemBranding(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}

		s.recordAudit(ctx, p.Username, "system.branding.reset", "system_branding", "global", "success", brandingAuditDetail{
			ResourceName: domain.DefaultSiteName,
			SiteName:     domain.DefaultSiteName,
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   p.AuthMethod,
		})

		return &brandingOutput{
			CacheControl: "no-cache",
			Body:         mapSystemBranding(domain.SystemBranding{}),
		}, nil
	})
}

func mapSystemBranding(b domain.SystemBranding) api.SystemBranding {
	out := api.SystemBranding{
		SiteName:         b.EffectiveSiteName(),
		Subtitle:         b.Subtitle,
		LightLogoDataURL: b.LightLogoDataURL,
		DarkLogoDataURL:  b.DarkLogoDataURL,
		HasLightLogo:     b.LightLogoDataURL != "",
		HasDarkLogo:      b.DarkLogoDataURL != "",
		IsCustom:         b.IsCustom(),
	}
	if !b.UpdatedAt.IsZero() {
		ts := b.UpdatedAt.UTC()
		out.UpdatedAt = &ts
	}
	return out
}

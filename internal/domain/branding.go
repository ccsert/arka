package domain

import (
	"strings"
	"time"
)

// DefaultSiteName is the built-in brand name displayed when custom branding is not configured.
const DefaultSiteName = "Arka"

// SystemBranding stores instance-wide white-label display settings (no HTTP json tags here).
type SystemBranding struct {
	SiteName         string
	Subtitle         string
	LightLogoDataURL string
	DarkLogoDataURL  string
	UpdatedAt        time.Time
}

// EffectiveSiteName returns the configured site name or DefaultSiteName when blank.
func (b SystemBranding) EffectiveSiteName() string {
	if trimmed := strings.TrimSpace(b.SiteName); trimmed != "" {
		return trimmed
	}
	return DefaultSiteName
}

// IsCustom reports whether any branding property differs from the built-in defaults.
func (b SystemBranding) IsCustom() bool {
	return strings.TrimSpace(b.SiteName) != "" ||
		strings.TrimSpace(b.Subtitle) != "" ||
		strings.TrimSpace(b.LightLogoDataURL) != "" ||
		strings.TrimSpace(b.DarkLogoDataURL) != ""
}

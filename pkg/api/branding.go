package api

import "time"

// SystemBranding describes instance-wide display branding returned to both anonymous and signed-in clients.
type SystemBranding struct {
	SiteName         string     `json:"siteName" doc:"Effective site name shown across console headers and page titles"`
	Subtitle         string     `json:"subtitle" doc:"Optional custom subtitle shown on the login screen"`
	LightLogoDataURL string     `json:"lightLogoDataUrl,omitempty" doc:"Optional base64 data URL logo for light theme"`
	DarkLogoDataURL  string     `json:"darkLogoDataUrl,omitempty" doc:"Optional base64 data URL logo for dark theme"`
	HasLightLogo     bool       `json:"hasLightLogo" doc:"Whether a custom light-theme logo is configured"`
	HasDarkLogo      bool       `json:"hasDarkLogo" doc:"Whether a custom dark-theme logo is configured"`
	IsCustom         bool       `json:"isCustom" doc:"Whether any branding setting overrides the built-in Arka defaults"`
	UpdatedAt        *time.Time `json:"updatedAt,omitempty" doc:"Last modification timestamp"`
}

// UpdateSystemBrandingRequest patches instance-wide branding settings. Omitted fields are preserved.
type UpdateSystemBrandingRequest struct {
	SiteName         *string `json:"siteName,omitempty" maxLength:"64" doc:"Custom site name (empty resets to Arka)"`
	Subtitle         *string `json:"subtitle,omitempty" maxLength:"120" doc:"Optional login screen subtitle"`
	LightLogoDataURL *string `json:"lightLogoDataUrl,omitempty" maxLength:"360000" doc:"Base64 data URL logo for light theme (max 256 KiB decoded)"`
	DarkLogoDataURL  *string `json:"darkLogoDataUrl,omitempty" maxLength:"360000" doc:"Base64 data URL logo for dark theme (max 256 KiB decoded)"`
	ClearLightLogo   bool    `json:"clearLightLogo,omitempty" doc:"Remove the custom light-theme logo"`
	ClearDarkLogo    bool    `json:"clearDarkLogo,omitempty" doc:"Remove the custom dark-theme logo"`
}

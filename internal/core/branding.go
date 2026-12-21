package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/domain"
)

const (
	MaxBrandingSiteNameLen = 64
	MaxBrandingSubtitleLen = 120
	MaxBrandingLogoBytes   = 256 * 1024
)

var (
	svgEventAttrRe  = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	svgExtHrefRe    = regexp.MustCompile(`(?i)(?:xlink:)?href\s*=\s*["']?\s*(?:https?:|//|javascript:|vbscript:|data:text/html)`)
	svgExtURLFuncRe = regexp.MustCompile(`(?i)url\(\s*["']?\s*(?:https?:|//|javascript:|vbscript:|data:text/html)`)
)

// SystemBrandingStore persists instance-wide site name and logo branding.
type SystemBrandingStore interface {
	GetSystemBranding(ctx context.Context) (domain.SystemBranding, error)
	PutSystemBranding(ctx context.Context, branding domain.SystemBranding) (domain.SystemBranding, error)
	DeleteSystemBranding(ctx context.Context) error
}

func (k *Kernel) SystemBrandingStore() (SystemBrandingStore, error) {
	s, ok := k.store.(SystemBrandingStore)
	if !ok {
		return nil, domain.StorageError("system branding store unavailable", nil)
	}
	return s, nil
}

// ValidateSystemBranding trims text fields and strictly validates optional logo data URLs.
func ValidateSystemBranding(b domain.SystemBranding) (domain.SystemBranding, error) {
	out := domain.SystemBranding{
		SiteName:         strings.TrimSpace(b.SiteName),
		Subtitle:         strings.TrimSpace(b.Subtitle),
		LightLogoDataURL: strings.TrimSpace(b.LightLogoDataURL),
		DarkLogoDataURL:  strings.TrimSpace(b.DarkLogoDataURL),
		UpdatedAt:        b.UpdatedAt,
	}
	if utf8.RuneCountInString(out.SiteName) > MaxBrandingSiteNameLen {
		return domain.SystemBranding{}, domain.InvalidInput("siteName must be at most 64 characters")
	}
	if utf8.RuneCountInString(out.Subtitle) > MaxBrandingSubtitleLen {
		return domain.SystemBranding{}, domain.InvalidInput("subtitle must be at most 120 characters")
	}
	if err := validateLogoDataURL("lightLogoDataUrl", out.LightLogoDataURL); err != nil {
		return domain.SystemBranding{}, err
	}
	if err := validateLogoDataURL("darkLogoDataUrl", out.DarkLogoDataURL); err != nil {
		return domain.SystemBranding{}, err
	}
	return out, nil
}

func validateLogoDataURL(field, raw string) error {
	if raw == "" {
		return nil
	}
	if !strings.HasPrefix(raw, "data:") {
		return domain.InvalidInput(field + " must be a base64 data URL")
	}
	header, payload, ok := strings.Cut(raw[len("data:"):], ",")
	if !ok {
		return domain.InvalidInput(field + " is malformed")
	}
	mime, isBase64 := strings.CutSuffix(strings.ToLower(strings.TrimSpace(header)), ";base64")
	if !isBase64 {
		return domain.InvalidInput(field + " must use base64 encoding")
	}
	switch mime {
	case "image/png", "image/webp", "image/jpeg", "image/x-icon", "image/vnd.microsoft.icon", "image/svg+xml":
	default:
		return domain.InvalidInput(field + " has unsupported image MIME type")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil {
		return domain.InvalidInput(field + " contains invalid base64 data")
	}
	if len(decoded) == 0 || len(decoded) > MaxBrandingLogoBytes {
		return domain.InvalidInput(field + " must be between 1 byte and 256 KiB")
	}
	switch mime {
	case "image/png":
		if !bytes.HasPrefix(decoded, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			return domain.InvalidInput(field + " content does not match PNG signature")
		}
	case "image/jpeg":
		if !bytes.HasPrefix(decoded, []byte{0xff, 0xd8, 0xff}) {
			return domain.InvalidInput(field + " content does not match JPEG signature")
		}
	case "image/webp":
		if len(decoded) < 12 || !bytes.Equal(decoded[0:4], []byte("RIFF")) || !bytes.Equal(decoded[8:12], []byte("WEBP")) {
			return domain.InvalidInput(field + " content does not match WebP signature")
		}
	case "image/x-icon", "image/vnd.microsoft.icon":
		if len(decoded) < 4 || !bytes.Equal(decoded[0:4], []byte{0x00, 0x00, 0x01, 0x00}) {
			return domain.InvalidInput(field + " content does not match ICO signature")
		}
	case "image/svg+xml":
		if err := validateSafeSVG(field, decoded); err != nil {
			return err
		}
	}
	return nil
}

func validateSafeSVG(field string, data []byte) error {
	if !utf8.Valid(data) {
		return domain.InvalidInput(field + " SVG must be valid UTF-8")
	}
	text := string(data)
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "<svg") || !strings.Contains(lower, "</svg>") {
		return domain.InvalidInput(field + " must be a valid SVG document")
	}
	for _, banned := range []string{
		"<script",
		"<foreignobject",
		"<iframe",
		"<object",
		"<embed",
		"javascript:",
		"vbscript:",
		"data:text/html",
	} {
		if strings.Contains(lower, banned) {
			return domain.InvalidInput(field + " SVG contains disallowed active content")
		}
	}
	if svgEventAttrRe.MatchString(text) {
		return domain.InvalidInput(field + " SVG must not contain event handler attributes")
	}
	if svgExtHrefRe.MatchString(text) || svgExtURLFuncRe.MatchString(text) {
		return domain.InvalidInput(field + " SVG must not reference external or active URLs")
	}
	return nil
}

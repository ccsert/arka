package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
)

const deniedAuditLimitPerMinute = 30

type auditDeniedWindow struct {
	count int
	until time.Time
}

// deniedAuditLimiter bounds 401/403 audit writes per client IP + path to prevent flood amplification.
type deniedAuditLimiter struct {
	mu      sync.Mutex
	windows map[string]auditDeniedWindow
	sweepAt time.Time
}

func (l *deniedAuditLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows == nil {
		l.windows = make(map[string]auditDeniedWindow)
	}
	if !now.Before(l.sweepAt) {
		for k, w := range l.windows {
			if !now.Before(w.until) {
				delete(l.windows, k)
			}
		}
		l.sweepAt = now.Add(time.Minute)
	}
	w, exists := l.windows[key]
	if !exists && len(l.windows) >= 8192 {
		return false
	}
	if !now.Before(w.until) {
		w = auditDeniedWindow{until: now.Add(time.Minute)}
	}
	if w.count >= deniedAuditLimitPerMinute {
		return false
	}
	w.count++
	l.windows[key] = w
	return true
}

func (s *Server) allowDeniedAudit(ip, path string) bool {
	return s.deniedAudits.allow(ip+"|"+path, time.Now().UTC())
}

func (s *Server) recordAudit(ctx context.Context, actor, action, resourceType, resourceID, outcome string, detail any) {
	if s.kernel == nil || s.kernel.Store() == nil {
		return
	}
	if actor == "" {
		actor = "anonymous"
	}
	if resourceID == "" {
		resourceID = "global"
	}
	var raw json.RawMessage
	if detail != nil {
		if encoded, err := json.Marshal(detail); err == nil {
			raw = encoded
		}
	}
	if err := s.kernel.Store().InsertAuditEvent(ctx, domain.AuditEvent{
		ID:           domain.NewAuditEventID(),
		Actor:        actor,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Outcome:      outcome,
		Detail:       raw,
		RequestID:    auth.RequestIDFrom(ctx),
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		slog.Warn("audit event persistence failed", "action", action, "resourceType", resourceType, "error", err)
		return
	}
	auth.MarkRequestAudited(ctx)
}

func (s *Server) recordPrincipalAudit(ctx context.Context, action, resourceType, resourceID, outcome string, detail any) {
	p := auth.PrincipalFrom(ctx)
	actor := p.Username
	if actor == "" {
		actor = "anonymous"
	}
	s.recordAudit(ctx, actor, action, resourceType, resourceID, outcome, detail)
}

type authLoginAuditDetail struct {
	ResourceName string `json:"resourceName,omitempty"`
	Username     string `json:"username,omitempty"`
	Role         string `json:"role,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Reason       string `json:"reason,omitempty"`
	ClientIP     string `json:"clientIp,omitempty"`
	AuthMethod   string `json:"authMethod,omitempty"`
}

type authFailureAuditDetail struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	Reason   string `json:"reason"`
	ClientIP string `json:"clientIp,omitempty"`
}

type userAuditDetail struct {
	ResourceName    string `json:"resourceName"`
	Role            string `json:"role,omitempty"`
	PreviousRole    string `json:"previousRole,omitempty"`
	Email           string `json:"email,omitempty"`
	Disabled        *bool  `json:"disabled,omitempty"`
	DisabledChanged bool   `json:"disabledChanged,omitempty"`
	PasswordReset   bool   `json:"passwordReset,omitempty"`
	ClientIP        string `json:"clientIp,omitempty"`
	AuthMethod      string `json:"authMethod,omitempty"`
}

type tokenAuditDetail struct {
	ResourceName string `json:"resourceName,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	Permission   string `json:"permission,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	ClientIP     string `json:"clientIp,omitempty"`
	AuthMethod   string `json:"authMethod,omitempty"`
}

type teamAuditDetail struct {
	ResourceName string   `json:"resourceName,omitempty"`
	Role         string   `json:"role,omitempty"`
	PreviousRole string   `json:"previousRole,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	MemberUserID string   `json:"memberUserId,omitempty"`
	ClientIP     string   `json:"clientIp,omitempty"`
	AuthMethod   string   `json:"authMethod,omitempty"`
}

type idpAuditDetail struct {
	ResourceName string `json:"resourceName,omitempty"`
	IssuerURL    string `json:"issuerUrl,omitempty"`
	Host         string `json:"host,omitempty"`
	Enabled      *bool  `json:"enabled,omitempty"`
	ClientIP     string `json:"clientIp,omitempty"`
	AuthMethod   string `json:"authMethod,omitempty"`
}

type storagePoolAuditDetail struct {
	ResourceName string `json:"resourceName,omitempty"`
	Driver       string `json:"driver,omitempty"`
	IsDefault    *bool  `json:"isDefault,omitempty"`
	ClientIP     string `json:"clientIp,omitempty"`
	AuthMethod   string `json:"authMethod,omitempty"`
}

type webhookAuditDetail struct {
	ResourceName string   `json:"resourceName,omitempty"`
	URL          string   `json:"url,omitempty"`
	Enabled      *bool    `json:"enabled,omitempty"`
	Events       []string `json:"events,omitempty"`
	ClientIP     string   `json:"clientIp,omitempty"`
	AuthMethod   string   `json:"authMethod,omitempty"`
}

type signingKeyAuditDetail struct {
	ResourceName string `json:"resourceName,omitempty"`
	Algorithm    string `json:"algorithm,omitempty"`
	Staged       bool   `json:"staged,omitempty"`
	RepoID       string `json:"repoId,omitempty"`
	ClientIP     string `json:"clientIp,omitempty"`
	AuthMethod   string `json:"authMethod,omitempty"`
}

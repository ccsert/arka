package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

type brandingAuditFakeStore struct {
	spi.Store
	mu       sync.Mutex
	branding domain.SystemBranding
	audits   []domain.AuditEvent
	users    map[domain.UserID]domain.User
	tokens   []domain.APIToken
}

func (f *brandingAuditFakeStore) GetSystemBranding(context.Context) (domain.SystemBranding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.branding, nil
}

func (f *brandingAuditFakeStore) PutSystemBranding(_ context.Context, b domain.SystemBranding) (domain.SystemBranding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b.UpdatedAt = time.Now().UTC()
	f.branding = b
	return b, nil
}

func (f *brandingAuditFakeStore) DeleteSystemBranding(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branding = domain.SystemBranding{}
	return nil
}

func (f *brandingAuditFakeStore) InsertAuditEvent(_ context.Context, ev domain.AuditEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, ev)
	return nil
}

func (f *brandingAuditFakeStore) GetUser(_ context.Context, id domain.UserID) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	if !ok {
		return domain.User{}, domain.NotFound("user not found")
	}
	return u, nil
}

func (f *brandingAuditFakeStore) GetUserByUsername(_ context.Context, name string) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if u.Username == name {
			return u, nil
		}
	}
	return domain.User{}, domain.NotFound("user not found")
}

func (f *brandingAuditFakeStore) ListUserTeams(context.Context, domain.UserID) ([]domain.Team, error) {
	return nil, nil
}

func (f *brandingAuditFakeStore) CreateAPIToken(_ context.Context, tok domain.APIToken) (domain.APIToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, tok)
	return tok, nil
}

func (f *brandingAuditFakeStore) recordedAudits() []domain.AuditEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.AuditEvent, len(f.audits))
	copy(out, f.audits)
	return out
}

func newBrandingAuditTestServer(t *testing.T) (*Server, *brandingAuditFakeStore, string, string) {
	t.Helper()
	adminID := domain.NewUserID()
	memberID := domain.NewUserID()
	adminUser := domain.User{ID: adminID, Username: "admin", Role: domain.RoleAdmin, PasswordHash: "unused"}
	memberUser := domain.User{ID: memberID, Username: "member", Role: domain.RoleMember, PasswordHash: "unused"}
	store := &brandingAuditFakeStore{
		users: map[domain.UserID]domain.User{adminID: adminUser, memberID: memberUser},
	}
	authSvc := auth.NewService(store, "branding-audit-test-secret", time.Hour)
	adminTok, _, err := authSvc.IssueSessionToken(adminUser)
	if err != nil {
		t.Fatal(err)
	}
	memberTok, _, err := authSvc.IssueSessionToken(memberUser)
	if err != nil {
		t.Fatal(err)
	}
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: authSvc})
	srv := NewServer(ServerOptions{Kernel: kernel})
	return srv, store, adminTok, memberTok
}

func TestSystemBrandingLifecycleAndValidation(t *testing.T) {
	srv, store, adminTok, memberTok := newBrandingAuditTestServer(t)
	h := srv.Handler()

	// Public GET returns defaults.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/system/branding", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET default branding: got %d %s", rec.Code, rec.Body)
	}
	var got api.SystemBranding
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SiteName != domain.DefaultSiteName || got.IsCustom {
		t.Fatalf("unexpected default branding: %+v", got)
	}

	// Member PUT is forbidden and audited as denied.
	doPut := func(token string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/system/branding", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	if rr := doPut(memberTok, map[string]string{"siteName": "Evil"}); rr.Code != http.StatusForbidden {
		t.Fatalf("member PUT expected 403, got %d %s", rr.Code, rr.Body)
	}
	audits := store.recordedAudits()
	if len(audits) != 1 || audits[0].Action != "auth.access.denied" || audits[0].Outcome != "denied" {
		t.Fatalf("expected denied audit event for member PUT, got %+v", audits)
	}

	// Reject XSS SVG & spoofed PNG.
	badSVG := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg><script>alert(1)</script></svg>`))
	if rr := doPut(adminTok, map[string]string{"lightLogoDataUrl": badSVG}); rr.Code != http.StatusBadRequest {
		t.Fatalf("XSS SVG expected 400, got %d %s", rr.Code, rr.Body)
	}
	eventSVG := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg onload="alert(1)"></svg>`))
	if rr := doPut(adminTok, map[string]string{"lightLogoDataUrl": eventSVG}); rr.Code != http.StatusBadRequest {
		t.Fatalf("onload SVG expected 400, got %d %s", rr.Code, rr.Body)
	}
	fakePNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("not-a-png"))
	if rr := doPut(adminTok, map[string]string{"darkLogoDataUrl": fakePNG}); rr.Code != http.StatusBadRequest {
		t.Fatalf("spoofed PNG expected 400, got %d %s", rr.Code, rr.Body)
	}

	// Admin PUT valid SVG + custom name.
	cleanSVG := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24"/></svg>`))
	rr := doPut(adminTok, map[string]string{"siteName": "Acme Vault", "subtitle": "Internal Hub", "lightLogoDataUrl": cleanSVG})
	if rr.Code != http.StatusOK {
		t.Fatalf("valid admin PUT expected 200, got %d %s", rr.Code, rr.Body)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SiteName != "Acme Vault" || !got.HasLightLogo || got.HasDarkLogo || !got.IsCustom {
		t.Fatalf("unexpected saved branding: %+v", got)
	}

	// Partial update preserves existing logo.
	rr = doPut(adminTok, map[string]string{"siteName": "Acme Registry"})
	if rr.Code != http.StatusOK {
		t.Fatalf("partial PUT expected 200, got %d %s", rr.Code, rr.Body)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SiteName != "Acme Registry" || !got.HasLightLogo {
		t.Fatalf("partial update should preserve light logo: %+v", got)
	}

	// Audit detail must NOT contain the base64 logo payload.
	for _, ev := range store.recordedAudits() {
		if strings.Contains(string(ev.Detail), "data:image/svg+xml") {
			t.Fatalf("audit detail leaked raw logo data URL: %s", ev.Detail)
		}
	}

	// Reset restores defaults.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/system/branding", nil)
	delReq.Header.Set("Authorization", "Bearer "+adminTok)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE branding expected 200, got %d %s", delRec.Code, delRec.Body)
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SiteName != domain.DefaultSiteName || got.IsCustom {
		t.Fatalf("expected reset branding, got %+v", got)
	}
}

func TestAuditInterceptionNoDuplicatesAndFailuresCaptured(t *testing.T) {
	srv, store, _, memberTok := newBrandingAuditTestServer(t)
	h := srv.Handler()

	// 1. Invalid bearer token emits auth.authenticate.failed.
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil)
	badReq.Header.Set("Authorization", "Bearer invalid-token")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", badRec.Code)
	}

	// 2. Failed login emits auth.login.failed without duplicating via safety net.
	loginBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "wrong"})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad login, got %d", loginRec.Code)
	}

	// 3. Token create emits exactly one token.create event.
	tokBody, _ := json.Marshal(map[string]any{"name": "ci-bot", "expiresInDays": 30})
	tokReq := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewReader(tokBody))
	tokReq.Header.Set("Content-Type", "application/json")
	tokReq.Header.Set("Authorization", "Bearer "+memberTok)
	tokRec := httptest.NewRecorder()
	h.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on token create, got %d %s", tokRec.Code, tokRec.Body)
	}

	audits := store.recordedAudits()
	var authFails, loginFails, tokenCreates int
	for _, ev := range audits {
		switch ev.Action {
		case "auth.authenticate.failed":
			authFails++
		case "auth.login.failed":
			loginFails++
		case "token.create":
			tokenCreates++
		}
	}
	if authFails != 1 || loginFails != 1 || tokenCreates != 1 {
		t.Fatalf("unexpected audit counts (authFail=%d loginFail=%d tokenCreate=%d): %+v", authFails, loginFails, tokenCreates, audits)
	}
}

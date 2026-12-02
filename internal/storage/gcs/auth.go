package gcs

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	metadataTokenURL  = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	maxCredentialSize = 64 << 10
)

type serviceAccount struct {
	email, keyID string
	key          *rsa.PrivateKey
	tokenURL     *url.URL
}

var (
	accountEmail = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+$`)
	bearerToken  = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
)

func parseServiceAccount(raw string) (*serviceAccount, error) {
	var key struct {
		Type       string `json:"type"`
		Email      string `json:"client_email"`
		PrivateKey string `json:"private_key"`
		KeyID      string `json:"private_key_id"`
		TokenURI   string `json:"token_uri"`
	}
	if len(raw) > maxCredentialSize || json.Unmarshal([]byte(raw), &key) != nil ||
		key.Type != "service_account" || !accountEmail.MatchString(key.Email) {
		return nil, errors.New("invalid GCS service account JSON")
	}
	tokenURL, err := secureURL(key.TokenURI)
	if err != nil {
		return nil, errors.New("invalid GCS service account token_uri")
	}
	block, rest := pem.Decode([]byte(key.PrivateKey))
	if block == nil || block.Type != "PRIVATE KEY" || len(rest) != 0 {
		return nil, errors.New("GCS service account requires a PKCS#8 RSA private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid GCS service account private key")
	}
	private, ok := parsed.(*rsa.PrivateKey)
	if !ok || private.N.BitLen() < 2048 || private.Validate() != nil {
		return nil, errors.New("invalid GCS service account RSA private key")
	}
	return &serviceAccount{email: key.Email, keyID: key.KeyID, key: private, tokenURL: tokenURL}, nil
}

func adcTokenSource() (tokenSource, error) {
	path := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")
	if path == "" {
		return fetchMetadataToken, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("open GCS application credentials")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCredentialSize {
		return nil, errors.New("invalid GCS application credentials file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxCredentialSize+1))
	if err != nil {
		return nil, errors.New("read GCS application credentials")
	}
	account, err := parseServiceAccount(string(data))
	if err != nil {
		return nil, err
	}
	return account.fetchToken, nil
}

func (a *serviceAccount) sign(message string) ([]byte, error) {
	digest := sha256.Sum256([]byte(message))
	return rsa.SignPKCS1v15(nil, a.key, crypto.SHA256, digest[:])
}

func (a *serviceAccount) assertion(now time.Time) (string, error) {
	header, _ := json.Marshal(struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
		KeyID     string `json:"kid,omitempty"`
	}{"RS256", "JWT", a.keyID})
	claims, _ := json.Marshal(struct {
		Issuer   string `json:"iss"`
		Scope    string `json:"scope"`
		Audience string `json:"aud"`
		IssuedAt int64  `json:"iat"`
		Expires  int64  `json:"exp"`
	}{a.email, "https://www.googleapis.com/auth/devstorage.read_write", a.tokenURL.String(),
		now.Unix(), now.Add(time.Hour).Unix()})
	jwt := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	sig, err := a.sign(jwt)
	if err != nil {
		return "", err
	}
	return jwt + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (a *serviceAccount) fetchToken(ctx context.Context) (accessToken, error) {
	assertion, err := a.assertion(time.Now())
	if err != nil {
		return accessToken{}, errors.New("sign GCS OAuth assertion")
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.tokenURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return accessToken{}, errors.New("build GCS OAuth request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := storageHTTPClient
	if loopback(a.tokenURL.Hostname()) {
		client = localHTTPClient
	}
	return requestToken(req, client, false)
}

func fetchMetadataToken(ctx context.Context) (accessToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataTokenURL, nil)
	if err != nil {
		return accessToken{}, errors.New("build GCS metadata request")
	}
	req.Header.Set("Metadata-Flavor", "Google")
	return requestToken(req, metadataClient, true)
}

type accessToken struct {
	value   string
	refresh time.Time
}

func requestToken(req *http.Request, client *http.Client, metadata bool) (accessToken, error) {
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return accessToken{}, transportError(req.Context(), "fetch access token")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return accessToken{}, statusError{"fetch access token", resp.StatusCode}
	}
	if metadata && resp.Header.Get("Metadata-Flavor") != "Google" {
		return accessToken{}, errors.New("invalid GCS metadata response")
	}
	var result struct {
		Token     string `json:"access_token"`
		TokenType string `json:"token_type"`
		ExpiresIn int64  `json:"expires_in"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCredentialSize+1))
	if err != nil {
		return accessToken{}, transportError(req.Context(), "read access token")
	}
	if len(body) > maxCredentialSize || json.Unmarshal(body, &result) != nil ||
		!bearerToken.MatchString(result.Token) || !strings.EqualFold(result.TokenType, "Bearer") ||
		result.ExpiresIn <= 0 || result.ExpiresIn > int64((24*time.Hour)/time.Second) {
		return accessToken{}, errors.New("invalid GCS access token response")
	}
	ttl := time.Duration(result.ExpiresIn) * time.Second
	if !time.Now().Before(started.Add(ttl)) {
		return accessToken{}, errors.New("expired GCS access token response")
	}
	return accessToken{result.Token, started.Add(ttl - min(time.Minute, ttl/10))}, nil
}

type tokenSource func(context.Context) (accessToken, error)

type tokenCache struct {
	fetch tokenSource
	lock  chan struct{}
	token accessToken
}

func newTokenCache(source tokenSource) *tokenCache {
	return &tokenCache{fetch: source, lock: make(chan struct{}, 1)}
}

func (c *tokenCache) get(ctx context.Context) (string, error) {
	select {
	case c.lock <- struct{}{}:
		defer func() { <-c.lock }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if time.Now().Before(c.token.refresh) {
		return c.token.value, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	token, err := c.fetch(ctx)
	if err != nil {
		return "", err
	}
	c.token = token
	return token.value, nil
}

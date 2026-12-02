package harbor

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/migration/sourcehttp"
	"github.com/ccsert/arka/internal/spi"
)

const manifestAccept = "application/vnd.oci.image.manifest.v1+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.artifact.manifest.v1+json"

func (d *Driver) DownloadAsset(ctx context.Context, src domain.MigrationSource, asset spi.RemoteAsset) (io.ReadCloser, string, error) {
	base, _, err := sourceBase(src)
	if err != nil {
		return nil, "", err
	}
	u, err := sourcehttp.DownloadURL(base, asset.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	accept := ""
	if strings.Contains(u.Path, "/manifests/") {
		accept = manifestAccept
	}
	resp, _, err := d.pull(ctx, src, d.download, u.String(), accept, "")
	if err != nil {
		return nil, "", err
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}

func (d *Driver) pull(ctx context.Context, src domain.MigrationSource, c *http.Client, endpoint, accept, token string) (*http.Response, string, error) {
	request := func(token string) (*http.Response, error) {
		req, err := sourcehttp.Request(ctx, endpoint, accept)
		if err != nil {
			return nil, err
		}
		if token != "" {
			if err := sourcehttp.RequireSecureCredentials(req.URL); err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+token)
		} else if err := sourcehttp.ApplyAuth(req, src); err != nil {
			return nil, err
		}
		return sourcehttp.Do(c, req, "Harbor registry")
	}
	resp, err := request(token)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenges := resp.Header.Values("WWW-Authenticate")
		_ = resp.Body.Close()
		token, err = d.exchange(ctx, src, challenges)
		if err != nil {
			return nil, "", err
		}
		resp, err = request(token)
		if err != nil {
			return nil, "", err
		}
	}
	if err := sourcehttp.Complete(resp, "Harbor registry download"); err != nil {
		_ = resp.Body.Close()
		return nil, "", err
	}
	return resp, token, nil
}

func (d *Driver) exchange(ctx context.Context, src domain.MigrationSource, challenges []string) (string, error) {
	params := bearerParams(challenges)
	base, _, err := sourceBase(src)
	if err != nil {
		return "", err
	}
	realm, err := base.Parse(params["realm"])
	if params["realm"] == "" || err != nil || realm.User != nil || realm.Fragment != "" || !sourcehttp.SameOrigin(base, realm) {
		return "", domain.UpstreamError("Harbor returned an invalid or cross-origin bearer token realm", nil)
	}
	// Even an anonymous exchange mints a bearer credential that the caller
	// would subsequently present to this registry.
	if err := sourcehttp.RequireSecureCredentials(realm); err != nil {
		return "", err
	}
	q := realm.Query()
	for _, key := range []string{"service", "scope"} {
		if value := params[key]; value != "" {
			q.Set(key, value)
		}
	}
	realm.RawQuery = q.Encode()
	var token struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if _, err := d.read(ctx, src, realm.String(), "registry token exchange", &token); err != nil {
		return "", err
	}
	if token.Token != "" {
		return token.Token, nil
	}
	if token.AccessToken == "" {
		return "", domain.UpstreamError("Harbor token response is missing a token", nil)
	}
	return token.AccessToken, nil
}

func bearerParams(challenges []string) map[string]string {
	for _, value := range challenges {
		scheme, rest, _ := strings.Cut(strings.TrimSpace(value), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			continue
		}
		params := make(map[string]string)
		for rest != "" {
			key, next, ok := strings.Cut(rest, "=")
			if !ok {
				break
			}
			next = strings.TrimSpace(next)
			var parameter string
			if strings.HasPrefix(next, "\"") {
				// Scopes can contain a comma inside the quoted action list.
				parameter, rest, ok = strings.Cut(next[1:], "\"")
				if !ok {
					return nil
				}
			} else {
				parameter, rest, _ = strings.Cut(next, ",")
			}
			params[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(parameter)
			rest = strings.TrimLeft(rest, ", \t")
		}
		return params
	}
	return nil
}

// Harbor expects nested repository names to be escaped twice in its management API.
func artifactEndpoint(base, project, image string) string {
	return base + "/api/v2.0/projects/" + url.PathEscape(project) + "/repositories/" +
		url.PathEscape(url.PathEscape(image)) + "/artifacts"
}

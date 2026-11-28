package apt

import (
	"context"
	"net/http"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type signatureWindow struct {
	date, refresh, expiry time.Time
}

func (cfg config) signatureWindow(now time.Time) signatureWindow {
	if cfg.SignatureRefreshSeconds == 0 {
		return signatureWindow{}
	}
	interval := time.Duration(cfg.SignatureRefreshSeconds) * time.Second
	start := now.Truncate(interval)
	return signatureWindow{start, start.Add(interval), start.Add(time.Duration(cfg.SignatureValiditySeconds) * time.Second)}
}

type releaseBundle struct {
	release, clear, detached spi.MetadataFile
	signedAt                 time.Time
}

func (d *Driver) signRelease(ctx context.Context, signer spi.MetadataSigner, repo domain.Repository, publicKey, data []byte) (releaseBundle, error) {
	clear, ok, err := signer.SignClearsign(ctx, repo, data)
	if err != nil {
		return releaseBundle{}, err
	}
	if !ok {
		return releaseBundle{}, domain.NotFound("APT signature not found")
	}
	if err := spi.CheckMetadataSigningKey(ctx, signer, repo, publicKey); err != nil {
		return releaseBundle{}, err
	}
	detached, ok, err := signer.SignDetachedASCII(ctx, repo, data)
	if err != nil {
		return releaseBundle{}, err
	}
	if !ok {
		return releaseBundle{}, domain.NotFound("APT signature not found")
	}
	if err := spi.CheckMetadataSigningKey(ctx, signer, repo, publicKey); err != nil {
		return releaseBundle{}, err
	}
	return releaseBundle{spi.NewMetadataFile(data), spi.NewMetadataFile(clear), spi.NewMetadataFile(detached), d.now().UTC()}, nil
}

func (b releaseBundle) serve(w http.ResponseWriter, r *http.Request, name, media string, window signatureWindow, now time.Time) {
	w.Header().Set("X-Arka-APT-Signed-At", b.signedAt.Format(time.RFC3339))
	w.Header().Set("X-Arka-APT-Refresh-At", window.refresh.Format(time.RFC3339))
	w.Header().Set("X-Arka-APT-Valid-Until", window.expiry.Format(time.RFC3339))
	if window.expiry.Sub(now) <= window.refresh.Sub(window.date) {
		w.Header().Set("Warning", `299 arka "APT Release is nearing expiry"`)
	}
	file := b.release
	switch name {
	case "InRelease":
		file = b.clear
	case "Release.gpg":
		file = b.detached
	}
	file.Serve(w, r, media)
}

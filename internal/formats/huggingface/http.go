package huggingface

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/ccsert/arka/internal/spi"
	"net/http"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func writeError(w http.ResponseWriter, err error) {
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if de, ok := domain.AsError(err); ok {
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func serveBytes(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", fmt.Sprintf("\"%x\"", sha256.Sum256(body)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

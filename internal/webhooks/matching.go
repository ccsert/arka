package webhooks

import (
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func matchesWebhook(wh domain.Webhook, ev spi.Event) bool {
	return wh.Enabled && matchesEvent(wh.Events, ev.Action) &&
		matchesRepositoryScope(wh.RepositoryIDs, ev) && matchesFormatScope(wh.Formats, ev)
}

func matchesRepositoryScope(scope []domain.RepoID, ev spi.Event) bool {
	return len(scope) == 0 || slices.ContainsFunc(scope, func(id domain.RepoID) bool {
		canonical := id.String()
		return strings.ToLower(ev.RepositoryID) == canonical || slices.ContainsFunc(ev.RepositoryIDs, func(candidate string) bool {
			return strings.ToLower(candidate) == canonical
		})
	})
}

func matchesFormatScope(scope []string, ev spi.Event) bool {
	return len(scope) == 0 || slices.ContainsFunc(scope, func(format string) bool {
		return format == strings.ToLower(ev.Format) || slices.ContainsFunc(ev.Formats, func(candidate string) bool {
			return format == strings.ToLower(candidate)
		})
	})
}

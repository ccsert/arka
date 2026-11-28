package scanner

import (
	"fmt"
	"io"
	"time"

	"github.com/ccsert/arka/internal/scanner/wire"
)

type databaseState string

const (
	dbReady   databaseState = "ready"
	dbExpired databaseState = "expired"
	dbMissing databaseState = "missing"
	dbError   databaseState = "error"
)

type toolchainStatus struct {
	wire.Toolchain
	dbState      databaseState
	importFailed bool
}

func (s *Server) currentToolchain(now time.Time) toolchainStatus {
	chain := toolchainStatus{dbState: dbError}
	if cached := s.toolchain.Load(); cached != nil {
		chain = *cached
	}
	chain.importFailed = s.importFailed.Load()
	if chain.importFailed {
		chain.dbState = dbError
	} else if chain.dbState == dbReady && s.cfg.DBValidateAge && now.Sub(chain.DBBuiltAt) > s.cfg.DBMaxAge {
		chain.dbState = dbExpired
	}
	chain.DBReady = chain.dbState == dbReady
	return chain
}

func writeDatabaseMetrics(w io.Writer, chain toolchainStatus, maxAge time.Duration, now time.Time) {
	builtAt, age := int64(0), float64(-1)
	if chain.dbState == dbReady || chain.dbState == dbExpired {
		builtAt = chain.DBBuiltAt.Unix()
		age = max(0, now.Sub(chain.DBBuiltAt).Seconds())
	}
	ready := 0
	if chain.DBReady {
		ready = 1
	}
	fmt.Fprintf(w, "# HELP arka_scanner_db_ready Whether the vulnerability database is ready (1 or 0).\n"+
		"# TYPE arka_scanner_db_ready gauge\narka_scanner_db_ready %d\n"+
		"# HELP arka_scanner_db_built_at_timestamp_seconds Vulnerability database build time in Unix seconds, or 0 if unavailable.\n"+
		"# TYPE arka_scanner_db_built_at_timestamp_seconds gauge\narka_scanner_db_built_at_timestamp_seconds %d\n"+
		"# HELP arka_scanner_db_age_seconds Vulnerability database age in seconds, or -1 if unavailable.\n"+
		"# TYPE arka_scanner_db_age_seconds gauge\narka_scanner_db_age_seconds %g\n"+
		"# HELP arka_scanner_db_max_age_seconds Configured vulnerability database age limit in seconds.\n"+
		"# TYPE arka_scanner_db_max_age_seconds gauge\narka_scanner_db_max_age_seconds %g\n"+
		"# HELP arka_scanner_db_status Current vulnerability database state (1 for the active state).\n"+
		"# TYPE arka_scanner_db_status gauge\n", ready, builtAt, age, maxAge.Seconds())
	for _, state := range [...]databaseState{dbReady, dbExpired, dbMissing, dbError} {
		value := 0
		if state == chain.dbState {
			value = 1
		}
		fmt.Fprintf(w, "arka_scanner_db_status{state=%q} %d\n", state, value)
	}
}

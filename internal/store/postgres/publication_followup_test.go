package postgres

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/hex"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/spi"
	storagefs "github.com/ccsert/arka/internal/storage/fs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLiveAdvisoryPublicationCancelsRunningSQLWithoutLosingLock(t *testing.T) {
	s, repo, _ := publicationFixture(t, "raw")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	peer, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close(context.Background())

	for _, timed := range []bool{true, false} {
		key := "running-sql:" + repo.ID.String()
		ok, err := s.TryWithAdvisoryLock(ctx, key, func(outer context.Context) error {
			var child context.Context
			var stop context.CancelFunc
			if timed {
				child, stop = context.WithTimeout(outer, 350*time.Millisecond)
			} else {
				child, stop = context.WithCancel(outer)
			}
			defer stop()
			var pid uint32
			err := s.WithPublication(child, repo.ID, func(txCtx context.Context) error {
				tx := txCtx.Value(publicationKey{}).(publication).tx
				pid = tx.Conn().PgConn().PID()
				if _, err := tx.Exec(txCtx, "UPDATE repositories SET description='uncommitted' WHERE id=$1", repo.ID); err != nil {
					return err
				}
				if !timed {
					timer := time.AfterFunc(200*time.Millisecond, stop)
					defer timer.Stop()
				}
				_, err := tx.Exec(txCtx, "SELECT pg_sleep(12)")
				return err
			})
			want := context.Canceled
			if timed {
				want = context.DeadlineExceeded
			}
			var pgErr *pgconn.PgError
			if !errors.Is(err, want) || !errors.As(err, &pgErr) || pgErr.Code != "57014" || outer.Err() != nil {
				t.Fatalf("timed=%v: cancellation=%v, outer=%v", timed, err, outer.Err())
			}
			var acquired bool
			if err := peer.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1,0))", key).Scan(&acquired); err != nil || acquired {
				t.Fatalf("peer acquired advisory lock during outer scope: %v, %v", acquired, err)
			}
			return s.WithPublication(outer, repo.ID, func(txCtx context.Context) error {
				tx := txCtx.Value(publicationKey{}).(publication).tx
				if tx.Conn().PgConn().PID() != pid {
					t.Fatal("publication replaced the lock-owning PostgreSQL connection")
				}
				var description string
				if err := tx.QueryRow(txCtx, "SELECT description FROM repositories WHERE id=$1", repo.ID).Scan(&description); err != nil {
					return err
				}
				if description == "uncommitted" {
					t.Fatal("canceled transaction did not roll back")
				}
				return nil
			})
		})
		if !ok || err != nil {
			t.Fatalf("advisory publication: acquired=%v, error=%v", ok, err)
		}
	}
}

// Trigger cancellation inside pgx's query entry point, before it sends SQL.
type boundaryCancelKey struct{}
type publicationBoundaryTracer struct{}

type publicationBoundaryCancellation struct {
	command string
	cancel  context.CancelFunc
}

func (publicationBoundaryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if hook, ok := ctx.Value(boundaryCancelKey{}).(publicationBoundaryCancellation); ok && data.SQL == hook.command {
		hook.cancel()
	}
	return ctx
}

func (publicationBoundaryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestLiveAdvisoryPublicationCancellationAtTransactionBoundaries(t *testing.T) {
	fixture, repo, _ := publicationFixture(t, "raw")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	config := fixture.pool.Config()
	config.ConnConfig.Tracer = publicationBoundaryTracer{}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{pool: pool, advisorySlots: make(chan struct{}, 1)}
	defer s.Close()
	peer, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close(context.Background())

	for _, test := range []struct {
		name, command string
		wantCommit    bool
	}{
		{name: "during commit dispatch", command: "commit", wantCommit: true},
		{name: "before commit decision"},
		{name: "during begin dispatch", command: "begin"},
	} {
		t.Run(test.name, func(t *testing.T) {
			key := "transaction-boundary:" + repo.ID.String()
			ok, err := s.TryWithAdvisoryLock(ctx, key, func(outer context.Context) error {
				session := outer.Value(advisoryPublicationKey{}).(*advisoryPublicationSession)
				pid := session.conn.Conn().PgConn().PID()
				child, stop := context.WithCancel(outer)
				defer stop()
				child = context.WithValue(child, boundaryCancelKey{}, publicationBoundaryCancellation{test.command, stop})
				err := s.WithPublication(child, repo.ID, func(txCtx context.Context) error {
					if test.command == "begin" {
						t.Error("publication callback started after cancellation at BEGIN")
					}
					tx := txCtx.Value(publicationKey{}).(publication).tx
					if _, err := tx.Exec(txCtx, "UPDATE repositories SET description=$2 WHERE id=$1", repo.ID, test.name); err != nil {
						return err
					}
					if test.command == "" {
						stop()
					}
					return nil
				})
				if test.wantCommit && err != nil || !test.wantCommit && !errors.Is(err, context.Canceled) {
					t.Errorf("boundary publication returned %v", err)
				}
				if child.Err() == nil || outer.Err() != nil {
					t.Errorf("expected only child to be canceled: child=%v, outer=%v", child.Err(), outer.Err())
				}

				var acquired bool
				if err := peer.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1,0))", key).Scan(&acquired); err != nil || acquired {
					if acquired {
						_, _ = peer.Exec(ctx, "SELECT pg_advisory_unlock(hashtextextended($1,0))", key)
					}
					t.Errorf("peer acquired outer session's lock: %v, %v", acquired, err)
				}
				return s.WithPublication(outer, repo.ID, func(txCtx context.Context) error {
					tx := txCtx.Value(publicationKey{}).(publication).tx
					if got := tx.Conn().PgConn().PID(); got != pid {
						t.Errorf("backend PID changed: %d -> %d", pid, got)
					}
					var description string
					if err := tx.QueryRow(txCtx, "SELECT description FROM repositories WHERE id=$1", repo.ID).Scan(&description); err != nil {
						return err
					}
					if (description == test.name) != test.wantCommit {
						t.Errorf("boundary write visibility: got %q, want commit=%v", description, test.wantCommit)
					}
					_, err := tx.Exec(txCtx, "UPDATE repositories SET description='reused session' WHERE id=$1", repo.ID)
					return err
				})
			})
			if !ok || err != nil {
				t.Fatalf("subsequent publication on the outer lock: acquired=%v, error=%v", ok, err)
			}
			var description string
			if err := peer.QueryRow(ctx, "SELECT description FROM repositories WHERE id=$1", repo.ID).Scan(&description); err != nil || description != "reused session" {
				t.Fatalf("reused session did not commit: %q, %v", description, err)
			}
		})
	}
}

func TestLiveSmallPoolHexPublicationAndConcurrentDelete(t *testing.T) {
	s, repo, _ := publicationFixture(t, "hex")
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := hex.New()
	k := publicationKernel(t, s, repo, bs, driver)
	if _, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "delete-me", Body: strings.NewReader("old")}); err != nil {
		t.Fatal(err)
	}
	rt := &pausedPubCatalog{Kernel: k, locked: make(chan struct{}), resume: make(chan struct{})}
	peer, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close(context.Background())
	var contents bytes.Buffer
	gz := gzip.NewWriter(&contents)
	writePublicationTar(t, gz, [2]string{"mix.exs", "fixture"})
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	writePublicationTar(t, &archive,
		[2]string{"VERSION", "3"},
		[2]string{"metadata.config", "{<<\"name\">>,<<\"demo\">>}.\n{<<\"version\">>,<<\"1.0.0\">>}.\n"},
		[2]string{"contents.tar.gz", contents.String()})
	const path = "tarballs/demo-1.0.0.tar"
	published := make(chan error, 1)
	go func() {
		ok, err := s.TryWithAdvisoryLock(ctx, "hex:"+repo.ID.String(), func(outer context.Context) error {
			_, err := driver.ImportAsset(auth.WithAssetOrigin(outer, "migration"), rt, repo, path, "", &archive, "")
			return err
		})
		if err == nil && !ok {
			err = errors.New("could not get advisory lock")
		}
		published <- err
		close(published)
	}()
	defer func() { cancel(); <-published }()
	select {
	case <-rt.locked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	deleted := make(chan error, 1)
	go func() {
		deleted <- s.DeleteAssetByPath(ctx, repo.ID, "delete-me")
		close(deleted)
	}()
	defer func() { cancel(); <-deleted }()
	for {
		var waiting bool
		err := peer.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'SELECT quota_bytes,%FOR NO KEY UPDATE')`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	close(rt.resume)
	for _, result := range []<-chan error{published, deleted} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for _, want := range []string{path, path + ".json"} {
		if _, err := s.GetAssetByPath(ctx, repo.ID, want); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.GetAssetByPath(ctx, repo.ID, "delete-me"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("delete did not commit: %v", err)
	}
}

func TestLiveWriteOncePubReimportKeepsPublishedMetadata(t *testing.T) {
	s, repo, _ := publicationFixture(t, "pub")
	ctx := t.Context()
	if _, err := s.pool.Exec(ctx, "UPDATE repositories SET write_policy='allow_once' WHERE id=$1", repo.ID); err != nil {
		t.Fatal(err)
	}
	repo.WritePolicy = domain.WriteOnce
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := pub.New()
	k := publicationKernel(t, s, repo, bs, driver)
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	writePublicationTar(t, gz, [2]string{"pubspec.yaml", "name: demo\nversion: 1.0.0\n"})
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	const path = "packages/demo/versions/1.0.0.tar.gz"
	var checksum, published string
	for i := range 2 {
		_, err := driver.ImportAsset(auth.WithAssetOrigin(ctx, "migration"), k, repo, path, "", bytes.NewReader(archive.Bytes()), "")
		if err != nil {
			t.Fatalf("import %d: %v", i+1, err)
		}
		asset, reader, err := k.GetAsset(ctx, repo, path+".json")
		if err != nil {
			t.Fatal(err)
		}
		var sidecar struct{ Published string }
		decodeErr := json.NewDecoder(reader).Decode(&sidecar)
		_ = reader.Close()
		if decodeErr != nil || sidecar.Published == "" {
			t.Fatalf("invalid version metadata: %+v, %v", sidecar, decodeErr)
		}
		if i == 0 {
			checksum, published = asset.SHA256, sidecar.Published
		} else if asset.SHA256 != checksum || sidecar.Published != published {
			t.Fatalf("metadata changed on reimport: checksum=%s, published=%s", asset.SHA256, sidecar.Published)
		}
	}
	if _, err := driver.ReindexRepository(ctx, k, repo); err != nil {
		t.Fatalf("reindex changed write-once metadata: %v", err)
	}
}

func writePublicationTar(t *testing.T, w io.Writer, entries ...[2]string) {
	t.Helper()
	tw := tar.NewWriter(w)
	for _, entry := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: entry[0], Mode: 0o600, Size: int64(len(entry[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, entry[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
}

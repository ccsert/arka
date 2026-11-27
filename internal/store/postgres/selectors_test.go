package postgres

import (
	"context"
	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"testing"
)

func TestLiveSelectorPreviewLimits(t *testing.T) {
	s, r, a := usageFixture(t)
	ctx := t.Context()
	// Zero-length assets exercise the bound without consuming fixture quota.
	_, err := s.pool.Exec(ctx, `INSERT INTO assets(id,repo_id,blob_id,path,size_bytes,sha256,sha1,md5)
	SELECT gen_random_uuid(),$1,$2,lpad(n::text,6,'0'),0,'','','' FROM generate_series(1,10001)n`, r.ID, a.BlobID)
	if err != nil {
		t.Fatal(err)
	}
	k := core.NewKernel(core.KernelOptions{Store: s, Auth: auth.NewService(s, "test", 0)})
	defer k.Shutdown(context.Background())
	p := domain.Principal{Role: domain.RoleAdmin, Authenticated: true}
	for _, tc := range []struct {
		expr string
		want int
	}{{`path =^ "/"`, 10000}, {`path == "/010001"`, 0}} {
		page, err := k.PreviewSelector(ctx, p, r.ID, tc.expr)
		if err != nil || page.Scanned != 10000 || page.Total != tc.want || len(page.Items) != min(10, tc.want) || page.TotalExact || !page.Truncated {
			t.Fatal(page, err)
		}
	}
}

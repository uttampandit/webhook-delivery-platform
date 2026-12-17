//go:build integration

package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
)

// Count pgx query calls, including transaction control. Never capture SQL
// arguments or payloads. Each benchmark owns one serial connection.
type claimProfile struct {
	calls int
}

func (p *claimProfile) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	p.calls++
	return ctx
}
func (*claimProfile) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// BenchmarkClaimDue measures a full destination batch, from locking rows to
// loading committed wire bodies. Use a fixed iteration count, e.g. -benchtime=20x.
func BenchmarkClaimDue(b *testing.B) {
	for _, size := range []int{1, 8, MaxClaimSlots} {
		b.Run(fmt.Sprintf("slots=%d", size), func(b *testing.B) {
			if b.N > 10000/size {
				b.Fatal("use -benchtime=20x to bound fixture size")
			}
			ctx, cancel := context.WithTimeout(b.Context(), 2*time.Minute)
			defer cancel()
			pool, _, ids := claimFixture(b, ctx, (b.N+1)*size)
			cfg := pool.Config()
			profile := &claimProfile{}
			cfg.ConnConfig.Tracer = profile
			cfg.MaxConns = 1
			cfg.MinConns = 0
			traced, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				b.Fatal(err)
			}
			defer traced.Close()
			repo, err := NewClaimRepository(traced, 30*time.Second, 3*time.Second)
			if err != nil {
				b.Fatal(err)
			}
			source := repo.ForDestination(config.FulfillmentDestination)
			run := func(offset int) {
				rows, err := source.ClaimDue(ctx, size)
				if err != nil || len(rows) != size {
					b.Fatalf("claimed %d of %d: %v", len(rows), size, err)
				}
				for j, row := range rows {
					if row.DeliveryID != ids[offset+j] || len(row.WireBody) == 0 {
						b.Fatal("unexpected order or missing payload")
					}
				}
			}
			run(0)
			profile.calls = 0
			b.ReportAllocs()
			b.ResetTimer()
			for i := 1; i <= b.N; i++ {
				run(i * size)
			}
			b.StopTimer()
			b.ReportMetric(float64(profile.calls)/float64(b.N), "queries/op")
		})
	}
}

//go:build integration

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/config"
)

func TestRoundRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	tenant := config.TenantID
	slot := Slot(time.Date(2026, 12, 22, 7, 6, 59, 0, time.UTC))
	if slot.Hour() != 6 || slot.Minute() != 37 || Slot(slot.Add(4*time.Hour)) != slot.Add(4*time.Hour) {
		t.Fatal(slot)
	}
	calls := 0
	work := func(context.Context) (bool, error) { calls++; return true, nil }
	fail := func(ctx context.Context) (bool, error) {
		if err := round(ctx, pool, tenant, slot, work); !errors.Is(err, ErrRoundBusy) {
			t.Error(err)
		}
		return true, context.Canceled
	}
	if err := round(ctx, pool, tenant, slot, fail); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for range 2 {
		if err := round(ctx, pool, tenant, slot, work); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	if _, err := MonitorStatus(ctx, pool, tenant); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := round(ctx, pool, tenant, slot.Add(time.Hour), work); err == nil {
		t.Fatal("cancel ignored")
	}
}

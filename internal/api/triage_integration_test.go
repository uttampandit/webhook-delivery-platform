//go:build integration

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
	"github.com/uttampandit/webhook-delivery-platform/internal/testutil"
)

func TestTriage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := testutil.NewDatabase(ctx, t)
	if err != nil {
		t.Fatal(err)
	}
	settings := testAPISettings(t)
	if err = store.Apply(ctx, db.Pool, testMigrationDir(t)); err != nil {
		t.Fatal(err)
	}
	if err = store.Seed(ctx, db.Pool, settings.Registry()); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(settings, store.NewAPIReadRepository(db.Pool))
	const list = "/v1/ci/attempts"
	const detail = "/v1/ci/investigation?id="
	if serve(h, http.MethodGet, list, "").Code != 401 || serve(h, http.MethodGet, detail+"1.1", "").Code != 401 {
		t.Fatal("anonymous read")
	}
	get := func(path string, code int) string {
		t.Helper()
		r := serve(h, http.MethodGet, path, "Bearer "+testAPIToken)
		if r.Code != code || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	if !strings.Contains(get(list, 200), "waiting") {
		t.Fatal("missing empty state")
	}
	get(list+"?cursor=invalid", 400)
	get(detail+"-1.1", 400)
	get(list+"?tenant=other", 400)
	get(list+"?repo=invalid", 400)
	const other = "00000000-0000-4000-8000-000000000099"
	_, err = db.Pool.Exec(ctx, `INSERT INTO tenants(id,name) VALUES($1,'other')`, other)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Pool.Exec(ctx, `INSERT INTO ci_sources SELECT id,1441693348,457711519,'main','uttampandit/webhook-delivery-platform','verify.yml',now(),now(),1,'partial_page' FROM tenants;
 INSERT INTO ci_attempts SELECT tenant_id,repository_id,workflow_id,branch,n,1,'success',now()-interval '1 minute',now(),now(),true,'javascript:alert(1)','[]' FROM ci_sources CROSS JOIN generate_series(1,11) n;`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Pool.Exec(ctx, "DELETE FROM ci_attempts WHERE tenant_id=$1 AND run_id=1", config.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	get(detail+"1.1", 404)
	if strings.Contains(get(detail+"11.1", 200), "javascript:") {
		t.Fatal("untrusted link")
	}
	_, err = db.Pool.Exec(ctx, "INSERT INTO ci_attempts SELECT tenant_id,repository_id,workflow_id,branch,12,1,'success',now(),now(),now(),true,'','[]' FROM ci_sources")
	if err != nil {
		t.Fatal(err)
	}
	var page store.TriagePage
	if json.Unmarshal([]byte(get(list, 200)), &page) != nil || page.Next != "3.1" || page.CIState != "partial" || len(page.Items) != 10 {
		t.Fatal(page)
	}
	if json.Unmarshal([]byte(get(list+"?cursor="+page.Next, 200)), &page) != nil || len(page.Items) != 1 || page.Items[0].RunID != 2 {
		t.Fatal(page)
	}
}

package subscriptions

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseUserinfoAndBackoff(t *testing.T) {
	q := ParseSubscriptionUserinfo("upload=100; download=400; total=1000; expire=1800000000")
	if q.State != "available" || q.RemainingBytes == nil || *q.RemainingBytes != 500 {
		t.Fatalf("unexpected quota: %+v", q)
	}
	ex := ParseSubscriptionUserinfo("upload=600; download=400; total=1000")
	if ex.State != "exhausted" || ex.RemainingBytes == nil || *ex.RemainingBytes != 0 {
		t.Fatalf("expected exhausted: %+v", ex)
	}
	unk := ParseSubscriptionUserinfo("")
	if unk.State != "unknown" {
		t.Fatalf("expected unknown: %+v", unk)
	}
	wantBackoffs := []int64{300, 900, 3600, 14400, 43200, 43200}
	for i, want := range wantBackoffs {
		if got := BackoffSeconds(i + 1); got != want {
			t.Fatalf("failures=%d got=%d want=%d", i+1, got, want)
		}
	}
}

func TestRefreshLifecycleLKGAndBackoff(t *testing.T) {
	var failMode atomic.Bool
	var payload atomic.Value
	payload.Store("proxies:\n  - {name: n1, type: http, server: 1.2.3.4, port: 443}\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode.Load() {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=100")
		_, _ = w.Write([]byte(payload.Load().(string)))
	}))
	defer srv.Close()

	now := time.Unix(1_700_000_000, 0)
	mgr := NewManager(t.TempDir())
	mgr.Clock = func() time.Time { return now }
	mgr.Client = srv.Client()

	if err := mgr.Upsert(Source{ID: "sub1", Section: "sub1", URL: srv.URL, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	res, err := mgr.Refresh(context.Background(), nil, false)
	if err != nil || len(res) != 1 || !res[0].Changed || res[0].Error != "" {
		t.Fatalf("first refresh failed: res=%+v err=%v", res, err)
	}
	firstDigest := res[0].Digest
	cachePath := mgr.List()[0].CachePath

	// Second refresh with identical body keeps changed=false.
	res, err = mgr.Refresh(context.Background(), nil, false)
	if err != nil || res[0].Changed || res[0].Digest != firstDigest {
		t.Fatalf("unchanged refresh unexpected: %+v err=%v", res, err)
	}

	// Failure preserves LKG cache file and sets 300s backoff.
	failMode.Store(true)
	res, err = mgr.Refresh(context.Background(), nil, false)
	if err != nil || res[0].Error == "" {
		t.Fatalf("expected error on failing refresh: %+v err=%v", res, err)
	}
	if b, err := os.ReadFile(cachePath); err != nil || string(b) != payload.Load().(string) {
		t.Fatalf("LKG cache corrupted: err=%v body=%q", err, b)
	}
	if got := mgr.List()[0].NextRetryAt; got != now.Unix()+300 {
		t.Fatalf("next_retry_at=%d want %d", got, now.Unix()+300)
	}

	// Within backoff window without force -> skipped with backoff.
	res, err = mgr.Refresh(context.Background(), nil, false)
	if err != nil || res[0].Error != "backoff" {
		t.Fatalf("expected backoff skip: %+v err=%v", res, err)
	}

	// Force ignores backoff and clears failure counter on recovery.
	failMode.Store(false)
	payload.Store("proxies:\n  - {name: n2, type: http, server: 1.2.3.5, port: 443}\n")
	res, err = mgr.Refresh(context.Background(), nil, true)
	if err != nil || res[0].Error != "" || !res[0].Changed {
		t.Fatalf("forced recovery refresh failed: %+v err=%v", res, err)
	}
	if s := mgr.List()[0]; s.ConsecutiveFailures != 0 || s.NextRetryAt != 0 {
		t.Fatalf("expected cleared backoff, got %+v", s)
	}
}

package openwrt

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnixHTTPClientClosesConnections(t *testing.T) {
	dir, err := os.MkdirTemp("", "nfuc-")
	if err != nil {
		t.Fatalf("MkdirTemp() failed: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen(unix) failed: %v", err)
	}
	defer ln.Close()

	var active atomic.Int64
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"version":"ok"}`))
		}),
		ConnState: func(_ net.Conn, st http.ConnState) {
			switch st {
			case http.StateNew:
				active.Add(1)
			case http.StateClosed, http.StateHijacked:
				active.Add(-1)
			}
		},
	}
	defer srv.Close()
	go func() { _ = srv.Serve(ln) }()

	for i := 0; i < 50; i++ {
		cli := UnixHTTPClient(sockPath, 2*time.Second)
		tr, ok := cli.Transport.(*http.Transport)
		if !ok || tr == nil || !tr.DisableKeepAlives {
			t.Fatalf("iteration %d: expected Transport with DisableKeepAlives=true, got %#v", i, cli.Transport)
		}
		resp, err := cli.Get("http://localhost/version")
		if err != nil {
			t.Fatalf("iteration %d: GET failed: %v", i, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("iteration %d: status=%d want 200", i, resp.StatusCode)
		}
	}

	deadline := time.Now().Add(time.Second)
	for active.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := active.Load(); got != 0 {
		t.Fatalf("expected 0 active unix connections after 50 ephemeral client calls, got %d", got)
	}
}

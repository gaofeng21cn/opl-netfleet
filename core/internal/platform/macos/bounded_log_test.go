package macos

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/compiler"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/prober"
	"github.com/gaofeng21cn/opl-netfleet/core/internal/reconciler"
)

func TestBoundedLogWriterCapsDiskFootprintAtTwoFiles(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "core.log")
	const capBytes = 1024 * 1024 // 1 MiB per file => <= 2 MiB total

	w, err := newBoundedLogWriter(logPath, capBytes)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a 5 MiB continuous Mihomo warning storm.
	chunk := bytes.Repeat([]byte("W"), 32*1024)
	for i := 0; i < 160; i++ { // 160 * 32 KiB = 5 MiB
		n, werr := w.Write(chunk)
		if werr != nil || n != len(chunk) {
			t.Fatalf("write %d failed: n=%d err=%v", i, n, werr)
		}
	}
	marker := []byte("\nLATEST_TAIL_MARKER\n")
	if _, err := w.Write(marker); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var totalBytes int64
	for _, ent := range entries {
		info, ierr := ent.Info()
		if ierr != nil {
			t.Fatal(ierr)
		}
		if info.Size() > capBytes {
			t.Fatalf("log file %s exceeded %d-byte cap: got %d", ent.Name(), capBytes, info.Size())
		}
		totalBytes += info.Size()
	}
	if len(entries) > 2 || totalBytes > 2*capBytes {
		t.Fatalf("expected <= 2 files and <= %d total bytes, got files=%d bytes=%d", 2*capBytes, len(entries), totalBytes)
	}

	tail := readBoundedLogTail(logPath, 24000)
	if len(tail) != 24000 || !bytes.HasSuffix(tail, marker) {
		t.Fatalf("expected 24000-byte tail ending with marker across rotated files, got len=%d", len(tail))
	}
}

func TestDesktopCheckActiveNodeHealthConcurrentMapSafety(t *testing.T) {
	probeLn, lerr := net.Listen("tcp", "127.0.0.1:0")
	if lerr != nil {
		t.Skipf("loopback tcp listen restricted in sandbox: %v", lerr)
	}
	_ = probeLn.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"delay":36}`))
	}))
	defer srv.Close()

	ctrlPort := srv.Listener.Addr().(*net.TCPAddr).Port
	rec := reconciler.New(reconciler.NoopPlatform{}, nil, "")
	defer rec.Close()

	routes := []reconciler.RouteState{
		{ID: "ru-1", EgressID: "overseas", SelectedLeaf: "[p1] TW 01", DataPath: "preferred"},
		{ID: "ru-2", EgressID: "gemini", SelectedLeaf: "[p1] TW 02", DataPath: "preferred"},
		{ID: "ru-3", EgressID: "openai", SelectedLeaf: "[p2] SG 01", DataPath: "preferred"},
		{ID: "ru-4", EgressID: "claude", SelectedLeaf: "[p2] JP 01", DataPath: "preferred"},
	}
	if err := rec.SetRoutes(context.Background(), routes); err != nil {
		t.Fatal(err)
	}

	app := &DesktopApp{
		state: DesktopState{
			Mode:  "netfleet",
			Ports: Ports{Controller: ctrlPort},
		},
		rec:    rec,
		health: prober.NewHealthTable(),
		manifest: &compiler.Manifest{
			Nodes: []compiler.ManifestNode{
				{ProviderID: "p1", Name: "TW 01", UID: "u-1", RegionID: "tw", Role: "primary"},
				{ProviderID: "p1", Name: "TW 02", UID: "u-2", RegionID: "tw", Role: "primary"},
				{ProviderID: "p2", Name: "SG 01", UID: "u-3", RegionID: "sg", Role: "reserve"},
				{ProviderID: "p2", Name: "JP 01", UID: "u-4", RegionID: "jp", Role: "reserve"},
			},
		},
	}

	now := time.Unix(1_700_030_000, 0)
	for i := 0; i < 20; i++ {
		app.checkActiveNodeHealthLocked(context.Background(), now.Add(time.Duration(i)*45*time.Second))
	}
	for _, uid := range []string{"u-1", "u-2", "u-3", "u-4"} {
		if s, ok := app.health.Get(uid); !ok || s.State != prober.Available {
			t.Fatalf("expected active node %s sampled Available in shared HealthTable, got %+v (ok=%v)", uid, s, ok)
		}
	}
}

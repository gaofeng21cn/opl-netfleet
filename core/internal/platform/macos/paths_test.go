package macos

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDefaultDataDirFollowsOPLPathsAndLegacyFallback(t *testing.T) {
	home := t.TempDir()
	canonical := filepath.Join(home, "Library", "Application Support", "OPL", "data", "opl-netfleet")
	legacy := filepath.Join(home, "Library", "Application Support", "OPL NetFleet")

	// 1. Fresh machine defaults to canonical OPLPaths data directory.
	got := ResolveDefaultDataDir(home, func(string) string { return "" })
	if got != canonical {
		t.Fatalf("fresh default = %q, want %q", got, canonical)
	}

	// 2. Pre-migration standalone CLI falls back to real legacy directory if canonical does not exist yet.
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	got = ResolveDefaultDataDir(home, func(string) string { return "" })
	if got != legacy {
		t.Fatalf("pre-migration fallback = %q, want %q", got, legacy)
	}

	// 3. Once canonical exists (or legacy is replaced by a compatibility symlink), canonical wins.
	if err := os.RemoveAll(legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(canonical, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canonical, legacy); err != nil {
		t.Fatal(err)
	}
	got = ResolveDefaultDataDir(home, func(string) string { return "" })
	if got != canonical {
		t.Fatalf("post-migration canonical = %q, want %q", got, canonical)
	}

	// 4. Environment overrides respect OPL_HOME, OPL_DATA_HOME, and NETFLEET_STATE_DIR precedence.
	envMap := map[string]string{
		"OPL_HOME": filepath.Join(home, "custom-opl"),
	}
	if got := ResolveDefaultDataDir(home, func(k string) string { return envMap[k] }); got != filepath.Join(home, "custom-opl", "data", "opl-netfleet") {
		t.Fatalf("OPL_HOME override = %q", got)
	}
	envMap["OPL_DATA_HOME"] = filepath.Join(home, "custom-data")
	if got := ResolveDefaultDataDir(home, func(k string) string { return envMap[k] }); got != filepath.Join(home, "custom-data", "opl-netfleet") {
		t.Fatalf("OPL_DATA_HOME override = %q", got)
	}
	envMap["NETFLEET_STATE_DIR"] = filepath.Join(home, "explicit-state")
	if got := ResolveDefaultDataDir(home, func(k string) string { return envMap[k] }); got != filepath.Join(home, "explicit-state") {
		t.Fatalf("NETFLEET_STATE_DIR override = %q", got)
	}
}

func TestResolveDefaultLogDirFollowsOPLPaths(t *testing.T) {
	home := t.TempDir()
	want := filepath.Join(home, "Library", "Logs", "OPL", "opl-netfleet")
	if got := ResolveDefaultLogDir(home, func(string) string { return "" }); got != want {
		t.Fatalf("default log dir = %q, want %q", got, want)
	}
	if got := ResolveDefaultLogDir(home, func(k string) string {
		if k == "OPL_LOG_HOME" {
			return "~/custom-logs"
		}
		return ""
	}); got != filepath.Join(home, "custom-logs", "opl-netfleet") {
		t.Fatalf("OPL_LOG_HOME override = %q", got)
	}
	if got := ResolveDefaultLogDir(home, func(k string) string {
		if k == "NETFLEET_LOG_DIR" {
			return "/tmp/nf-logs"
		}
		return ""
	}); got != "/tmp/nf-logs" {
		t.Fatalf("NETFLEET_LOG_DIR override = %q", got)
	}
}

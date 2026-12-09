package macos

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	FamilySlug            = "opl-netfleet"
	LegacySupportDirName  = "OPL NetFleet"
	CanonicalCacheBundle  = "com.onepersonlab.opl-netfleet"
)

// ResolveDefaultDataDir resolves the macOS NetFleet user data/state directory following the OPLPaths contract:
//  1. NETFLEET_STATE_DIR (explicit override)
//  2. OPL_DATA_HOME/opl-netfleet
//  3. OPL_HOME/data/opl-netfleet
//  4. ~/Library/Application Support/OPL/data/opl-netfleet (canonical default; falls back to legacy
//     ~/Library/Application Support/OPL NetFleet only when invoked standalone before GUI migration).
func ResolveDefaultDataDir(home string, getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if explicit := strings.TrimSpace(getenv("NETFLEET_STATE_DIR")); explicit != "" {
		return expandTilde(explicit, home)
	}
	if oplData := strings.TrimSpace(getenv("OPL_DATA_HOME")); oplData != "" {
		return filepath.Join(expandTilde(oplData, home), FamilySlug)
	}
	if oplHome := strings.TrimSpace(getenv("OPL_HOME")); oplHome != "" {
		return filepath.Join(expandTilde(oplHome, home), "data", FamilySlug)
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	canonical := filepath.Join(home, "Library", "Application Support", "OPL", "data", FamilySlug)
	if info, err := os.Stat(canonical); err == nil && info.IsDir() {
		return canonical
	}
	legacy := filepath.Join(home, "Library", "Application Support", LegacySupportDirName)
	if linfo, err := os.Lstat(legacy); err == nil && linfo.IsDir() && (linfo.Mode()&os.ModeSymlink) == 0 {
		return legacy
	}
	return canonical
}

// ResolveDefaultLogDir resolves the macOS NetFleet log directory following the OPLPaths contract:
//  1. NETFLEET_LOG_DIR (explicit override)
//  2. OPL_LOG_HOME/opl-netfleet
//  3. ~/Library/Logs/OPL/opl-netfleet
func ResolveDefaultLogDir(home string, getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if explicit := strings.TrimSpace(getenv("NETFLEET_LOG_DIR")); explicit != "" {
		return expandTilde(explicit, home)
	}
	if oplLogs := strings.TrimSpace(getenv("OPL_LOG_HOME")); oplLogs != "" {
		return filepath.Join(expandTilde(oplLogs, home), FamilySlug)
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, "Library", "Logs", "OPL", FamilySlug)
}

func expandTilde(p, home string) string {
	if p == "~" && home != "" {
		return home
	}
	if strings.HasPrefix(p, "~/") && home != "" {
		return filepath.Join(home, strings.TrimPrefix(p, "~/"))
	}
	return p
}

package macos

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gaofeng21cn/opl-netfleet/core/internal/policy"
)

const (
	zashboardReleaseURL = "https://api.github.com/repos/Zephyruso/zashboard/releases/latest"
	zashboardAssetName  = "dist-cdn-fonts.zip"
	zashboardRootURL    = "https://github.com/Zephyruso/zashboard/releases"
	maxPanelEntries     = 2048
	maxPanelBytes       = 128 << 20
	maxDownloadBytes    = 32 << 20
)

type RulesetLock struct {
	Schema   string `json:"schema"`
	Rulesets []struct {
		ID        string `json:"id"`
		SHA256    string `json:"sha256"`
		SizeBytes int64  `json:"size_bytes"`
	} `json:"rulesets"`
}

type PanelState struct {
	Schema      string `json:"schema"`
	Version     string `json:"version,omitempty"`
	Source      string `json:"source"`
	IndexSHA256 string `json:"index_sha256,omitempty"`
	UpdatedAt   *int64 `json:"updated_at"`
}

type UpdateCandidate struct {
	Installed       string `json:"installed,omitempty"`
	Available       string `json:"available,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	URL             string `json:"url,omitempty"`
	Size            int64  `json:"size,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	Error           string `json:"error,omitempty"`
}

type UpdateStatus struct {
	Schema    string           `json:"schema"`
	CheckedAt int64            `json:"checked_at"`
	Panel     *UpdateCandidate `json:"panel"`
	Errors    []string         `json:"errors"`
}

// InstallBuiltin verifies locked base-v2 and .mrs ruleset hashes and stages them into stateDir.
func InstallBuiltin(builtinRoot, stateDir string) error {
	if builtinRoot == "" {
		return nil
	}
	lockBytes, err := os.ReadFile(filepath.Join(builtinRoot, "rulesets.lock.json"))
	if err != nil {
		return err
	}
	var lock RulesetLock
	if err := json.Unmarshal(lockBytes, &lock); err != nil || lock.Schema != "opl-netfleet-ruleset-lock.v1" {
		return errors.New("invalid_ruleset_lock")
	}

	staged := make(map[string][]byte, len(lock.Rulesets)+3)
	if baseBytes, err := os.ReadFile(filepath.Join(builtinRoot, "policy-sources", "base-v2.json")); err == nil {
		staged[filepath.Join("policy-sources", "base-v2.json")] = baseBytes
	}
	for _, extraName := range []string{"probes.v1.json", "direct-cdn.v1.json", "rulesets.lock.json"} {
		if extraBytes, err := os.ReadFile(filepath.Join(builtinRoot, extraName)); err == nil {
			staged[extraName] = extraBytes
		}
	}
	validID := regexp.MustCompile(`^[a-z0-9-]+$`)
	for _, r := range lock.Rulesets {
		if !validID.MatchString(r.ID) {
			return errors.New("invalid_ruleset_id")
		}
		raw, err := os.ReadFile(filepath.Join(builtinRoot, "rulesets", r.ID+".mrs"))
		if err != nil {
			return errors.New("builtin_ruleset_missing")
		}
		sum := sha256.Sum256(raw)
		if int64(len(raw)) != r.SizeBytes || hex.EncodeToString(sum[:]) != r.SHA256 {
			return errors.New("builtin_ruleset_mismatch")
		}
		staged[filepath.Join("backend", "run", "rulesets", r.ID+".mrs")] = raw
	}
	for rel, raw := range staged {
		target := filepath.Join(stateDir, rel)
		if cur, err := os.ReadFile(target); err == nil && bytes.Equal(cur, raw) {
			continue
		}
		if err := atomicWriteBytes(target, raw, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// VerifyInstalledBuiltin checks staged .mrs assets against rulesets.lock.json.
func VerifyInstalledBuiltin(builtinRoot, stateDir string) error {
	if builtinRoot == "" {
		return nil
	}
	lockBytes, err := os.ReadFile(filepath.Join(builtinRoot, "rulesets.lock.json"))
	if err != nil {
		return err
	}
	var lock RulesetLock
	if err := json.Unmarshal(lockBytes, &lock); err != nil {
		return err
	}
	for _, r := range lock.Rulesets {
		raw, err := os.ReadFile(filepath.Join(stateDir, "backend", "run", "rulesets", r.ID+".mrs"))
		if err != nil {
			return errors.New("builtin_ruleset_missing")
		}
		sum := sha256.Sum256(raw)
		if int64(len(raw)) != r.SizeBytes || hex.EncodeToString(sum[:]) != r.SHA256 {
			return errors.New("builtin_ruleset_mismatch")
		}
	}
	return nil
}

// PanelManager manages the local Zashboard directory copy and verified updates.
type PanelManager struct {
	DashboardRoot string
	MetaPath      string
	PanelRoot     string
	StatePath     string
	UpdatePath    string
	Client        *http.Client
}

func (p *PanelManager) Seed() (*PanelState, error) {
	if p.DashboardRoot == "" {
		return nil, nil
	}
	if _, err := os.Stat(filepath.Join(p.DashboardRoot, "index.html")); err != nil {
		return nil, nil
	}
	if b, err := os.ReadFile(p.StatePath); err == nil {
		var cur PanelState
		if json.Unmarshal(b, &cur) == nil {
			if _, ierr := os.Stat(filepath.Join(p.PanelRoot, "index.html")); ierr == nil {
				return &cur, nil
			}
		}
	}
	if err := CopyPanelTree(p.DashboardRoot, p.PanelRoot); err != nil {
		return nil, err
	}
	var meta struct {
		Version     string `json:"version"`
		IndexSHA256 string `json:"index_sha256"`
	}
	if b, err := os.ReadFile(p.MetaPath); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	if meta.IndexSHA256 == "" {
		if raw, err := os.ReadFile(filepath.Join(p.PanelRoot, "index.html")); err == nil {
			sum := sha256.Sum256(raw)
			meta.IndexSHA256 = hex.EncodeToString(sum[:])
		}
	}
	st := PanelState{
		Schema:      "opl-netfleet-macos-panel-state.v1",
		Version:     meta.Version,
		Source:      "bundled",
		IndexSHA256: meta.IndexSHA256,
	}
	if err := policy.AtomicWriteJSON(p.StatePath, st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (p *PanelManager) ReadState() *PanelState {
	b, err := os.ReadFile(p.StatePath)
	if err != nil {
		return nil
	}
	var st PanelState
	if json.Unmarshal(b, &st) != nil {
		return nil
	}
	return &st
}

func (p *PanelManager) CheckUpdates(ctx context.Context, force bool) UpdateStatus {
	cur := p.ReadState()
	curVer := ""
	if cur != nil {
		curVer = cur.Version
	}
	if !force {
		if raw, err := os.ReadFile(p.UpdatePath); err == nil {
			var cached UpdateStatus
			if json.Unmarshal(raw, &cached) == nil && time.Now().Unix()-cached.CheckedAt < 86400 {
				if cached.Panel != nil && cached.Panel.Installed == curVer {
					return cached
				}
			}
		}
	}
	st := UpdateStatus{
		Schema:    "opl-netfleet-macos-updates.v1",
		CheckedAt: time.Now().Unix(),
		Errors:    []string{},
	}
	body, err := p.fetchBounded(ctx, zashboardReleaseURL, "application/json", 1<<20, 15*time.Second)
	if err != nil {
		st.Errors = append(st.Errors, "panel:"+err.Error())
		st.Panel = &UpdateCandidate{Installed: curVer, Error: "update_check_failed"}
		_ = policy.AtomicWriteJSON(p.UpdatePath, st)
		return st
	}
	var rel struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Size               int64  `json:"size"`
			Digest             string `json:"digest"`
		} `json:"assets"`
	}
	if json.Unmarshal(body, &rel) != nil || rel.Draft || rel.Prerelease || !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(rel.TagName) {
		st.Panel = &UpdateCandidate{Installed: curVer, Error: "update_release_invalid"}
		_ = policy.AtomicWriteJSON(p.UpdatePath, st)
		return st
	}
	expectedURL := fmt.Sprintf("%s/download/%s/%s", zashboardRootURL, rel.TagName, zashboardAssetName)
	var found *UpdateCandidate
	for _, a := range rel.Assets {
		if a.Name == zashboardAssetName && a.BrowserDownloadURL == expectedURL && a.Size > 0 && a.Size <= maxDownloadBytes && strings.HasPrefix(a.Digest, "sha256:") && len(a.Digest) == 71 {
			found = &UpdateCandidate{
				Installed:       curVer,
				Available:       rel.TagName,
				UpdateAvailable: newerSemver(rel.TagName, curVer),
				URL:             a.BrowserDownloadURL,
				Size:            a.Size,
				SHA256:          strings.TrimPrefix(a.Digest, "sha256:"),
			}
			break
		}
	}
	if found == nil {
		found = &UpdateCandidate{Installed: curVer, Error: "update_release_invalid"}
	}
	st.Panel = found
	_ = policy.AtomicWriteJSON(p.UpdatePath, st)
	return st
}

func (p *PanelManager) ApplyUpdate(ctx context.Context, runtimeDir string) (map[string]any, error) {
	st := p.CheckUpdates(ctx, true)
	cand := st.Panel
	if cand == nil || !cand.UpdateAvailable || cand.URL == "" || cand.SHA256 == "" {
		msg := "dashboard_candidate_unavailable"
		if cand != nil && cand.Error != "" {
			msg = cand.Error
		}
		return nil, errors.New(msg)
	}
	raw, err := p.fetchBounded(ctx, cand.URL, "application/octet-stream", maxDownloadBytes, 120*time.Second)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	if int64(len(raw)) != cand.Size || hex.EncodeToString(sum[:]) != cand.SHA256 {
		return nil, errors.New("dashboard_asset_mismatch")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(zr.File) == 0 || len(zr.File) > maxPanelEntries {
		return nil, errors.New("dashboard_archive_invalid")
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(p.PanelRoot), ".panel-update-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	var total int64
	var indexBytes []byte
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "dist/") || strings.Contains(f.Name, "..") || f.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("dashboard_archive_unsafe_entry")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		total += int64(f.UncompressedSize64)
		if total > maxPanelBytes {
			return nil, errors.New("dashboard_archive_too_large")
		}
		rel := strings.TrimPrefix(f.Name, "dist/")
		if rel == "" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, maxPanelBytes+1))
		rc.Close()
		if rerr != nil {
			return nil, rerr
		}
		if rel == "index.html" {
			indexBytes = data
		}
		if err := atomicWriteBytes(filepath.Join(tmpDir, rel), data, 0o644); err != nil {
			return nil, err
		}
	}
	if len(indexBytes) == 0 {
		return nil, errors.New("dashboard_index_missing")
	}
	_ = os.RemoveAll(p.PanelRoot)
	if err := os.Rename(tmpDir, p.PanelRoot); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	idxSum := sha256.Sum256(indexBytes)
	prev := cand.Installed
	nextState := PanelState{
		Schema:      "opl-netfleet-macos-panel-state.v1",
		Version:     cand.Available,
		Source:      "update",
		IndexSHA256: hex.EncodeToString(idxSum[:]),
		UpdatedAt:   &now,
	}
	if err := policy.AtomicWriteJSON(p.StatePath, nextState); err != nil {
		return nil, err
	}
	if runtimeDir != "" {
		if _, err := os.Stat(runtimeDir); err == nil {
			_ = CopyPanelTree(p.PanelRoot, filepath.Join(runtimeDir, "ui"))
		}
	}
	return map[string]any{"ok": true, "version": cand.Available, "previous": prev}, nil
}

func (p *PanelManager) fetchBounded(ctx context.Context, rawURL, accept string, maxBytes int64, timeout time.Duration) ([]byte, error) {
	c := p.Client
	if c == nil {
		c = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "OPL-NetFleet")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("update_request_failed:%d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, errors.New("update_response_too_large")
	}
	return body, nil
}

// CopyPanelTree replaces dst with a plain-file copy of src (no symlinks).
func CopyPanelTree(src, dst string) error {
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".panel-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	err = filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("panel_symlink_rejected")
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(tmp, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return atomicWriteBytes(target, b, 0o644)
	})
	if err != nil {
		return err
	}
	_ = os.RemoveAll(dst)
	return os.Rename(tmp, dst)
}

func atomicWriteBytes(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".nf-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func newerSemver(cand, inst string) bool {
	parse := func(v string) ([3]int, bool) {
		v = strings.TrimPrefix(v, "v")
		var out [3]int
		n, _ := fmt.Sscanf(v, "%d.%d.%d", &out[0], &out[1], &out[2])
		return out, n == 3
	}
	c, cok := parse(cand)
	if !cok {
		return false
	}
	i, iok := parse(inst)
	if !iok {
		return true
	}
	for k := 0; k < 3; k++ {
		if c[k] != i[k] {
			return c[k] > i[k]
		}
	}
	return false
}

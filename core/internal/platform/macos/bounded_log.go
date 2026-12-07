package macos

import (
	"os"
	"path/filepath"
	"sync"
)

const maxCoreLogFileBytes = 1 << 20 // 1 MiB per file, max 2 files (<= 2 MiB total disk footprint)

// boundedLogWriter caps Mihomo stdout/stderr persistence to at most 2 * maxBytes
// on disk (path and path+".1") so error storms never cause unbounded storage growth.
type boundedLogWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	file     *os.File
	size     int64
	closed   bool
}

func newBoundedLogWriter(path string, maxBytes int64) (*boundedLogWriter, error) {
	if maxBytes <= 0 {
		maxBytes = maxCoreLogFileBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	w := &boundedLogWriter{path: path, maxBytes: maxBytes}
	if info, err := os.Stat(path); err == nil && info.Size() >= maxBytes {
		_ = os.Rename(path, path+".1")
	}
	if err := w.openLocked(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *boundedLogWriter) openLocked() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	var sz int64
	if info, statErr := f.Stat(); statErr == nil {
		sz = info.Size()
	}
	w.file = f
	w.size = sz
	return nil
}

func (w *boundedLogWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	_ = os.Rename(w.path, w.path+".1")
	w.size = 0
	return w.openLocked()
}

func (w *boundedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	total := len(p)
	for len(p) > 0 {
		if w.file == nil {
			if err := w.openLocked(); err != nil {
				return total - len(p), err
			}
		}
		if w.size >= w.maxBytes {
			if err := w.rotateLocked(); err != nil {
				return total - len(p), err
			}
		}
		space := w.maxBytes - w.size
		chunk := p
		if int64(len(chunk)) > space {
			chunk = chunk[:space]
		}
		n, err := w.file.Write(chunk)
		w.size += int64(n)
		p = p[n:]
		if err != nil {
			return total - len(p), err
		}
	}
	return total, nil
}

func (w *boundedLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func readBoundedLogTail(path string, maxTail int) []byte {
	if maxTail <= 0 {
		maxTail = 24000
	}
	cur, _ := os.ReadFile(path)
	if len(cur) >= maxTail {
		return cur[len(cur)-maxTail:]
	}
	prev, err := os.ReadFile(path + ".1")
	if err != nil || len(prev) == 0 {
		return cur
	}
	need := maxTail - len(cur)
	if len(prev) > need {
		prev = prev[len(prev)-need:]
	}
	out := make([]byte, 0, len(prev)+len(cur))
	out = append(out, prev...)
	out = append(out, cur...)
	return out
}

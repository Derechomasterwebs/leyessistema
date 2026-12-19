package pdf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ErrUnavailable is returned when the WeasyPrint CLI binary is not installed.
var ErrUnavailable = errors.New("weasyprint no está instalado en el servidor")

// Default cache bounds to keep disk usage small without hurting repeat downloads.
const (
	DefaultCacheMaxBytes int64 = 200 << 20 // 200 MiB
	DefaultCacheMaxAge         = 14 * 24 * time.Hour
)

// Service generates editorial A4 PDFs via WeasyPrint and caches them on disk.
type Service struct {
	bin      string
	cacheDir string
}

func NewService(bin, cacheDir string) *Service {
	if strings.TrimSpace(bin) == "" {
		bin = "weasyprint"
	}
	return &Service{bin: bin, cacheDir: cacheDir}
}

// Available reports whether the WeasyPrint binary is present on PATH.
func (s *Service) Available() bool {
	_, err := exec.LookPath(s.bin)
	return err == nil
}

// RenderOrCached returns the path to a cached PDF for cacheKey, generating it
// from htmlDoc via WeasyPrint if not yet cached.
func (s *Service) RenderOrCached(ctx context.Context, cacheKey string, htmlDoc []byte) (string, error) {
	if !s.Available() {
		return "", ErrUnavailable
	}
	if err := os.MkdirAll(s.cacheDir, 0o750); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(cacheKey))
	outPath := filepath.Join(s.cacheDir, hex.EncodeToString(sum[:])+".pdf")
	if st, err := os.Stat(outPath); err == nil && st.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(outPath, now, now)
		return outPath, nil
	}

	tmpHTML, err := os.CreateTemp(s.cacheDir, "leyes-pdf-*.html")
	if err != nil {
		return "", err
	}
	tmpHTMLPath := tmpHTML.Name()
	defer os.Remove(tmpHTMLPath)

	if _, err := tmpHTML.Write(htmlDoc); err != nil {
		_ = tmpHTML.Close()
		return "", err
	}
	if err := tmpHTML.Close(); err != nil {
		return "", err
	}

	tmpPDF := outPath + ".tmp"
	cmd := exec.CommandContext(ctx, s.bin, tmpHTMLPath, tmpPDF)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmpPDF)
		return "", fmt.Errorf("weasyprint error: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := os.Rename(tmpPDF, outPath); err != nil {
		_ = os.Remove(tmpPDF)
		return "", err
	}
	return outPath, nil
}

// PruneCache deletes cached PDFs older than maxAge and, if total size still
// exceeds maxBytes, removes least-recently-used entries until under budget.
func (s *Service) PruneCache(maxBytes int64, maxAge time.Duration) (removed int, freedBytes int64) {
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	if maxAge <= 0 {
		maxAge = DefaultCacheMaxAge
	}
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		return 0, 0
	}
	type fileInfo struct {
		path string
		size int64
		mod  time.Time
	}
	cutoff := time.Now().Add(-maxAge)
	var remaining []fileInfo
	var total int64

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pdf") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(s.cacheDir, e.Name())
		if info.ModTime().Before(cutoff) {
			if os.Remove(p) == nil {
				removed++
				freedBytes += info.Size()
				continue
			}
		}
		remaining = append(remaining, fileInfo{path: p, size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}

	if total <= maxBytes {
		return removed, freedBytes
	}
	sort.Slice(remaining, func(i, j int) bool {
		return remaining[i].mod.Before(remaining[j].mod)
	})
	for _, f := range remaining {
		if total <= maxBytes {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
			removed++
			freedBytes += f.size
		}
	}
	return removed, freedBytes
}

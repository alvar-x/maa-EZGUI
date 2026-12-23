package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const apkCacheTTL = 24 * time.Hour

// The metadata URL can contain a short-lived CDN token. Bind the cache to
// the actual release, independently of that token and the display name.
func apkCacheKey(v Manifest) string {
	identity := fmt.Sprintf("%d/%d/%s/%s", v.VersionCode, v.Size, v.SHA256, v.MD5)
	return fmt.Sprintf("%x.apk", sha256.Sum256([]byte(identity)))
}

func (m *Manager) apkCacheDir() string {
	return filepath.Join(m.DataDir, "apk-cache")
}

// Called under the update lock. Sweeps expired/unmatched entries and keeps at most one valid .apk.
func (m *Manager) pruneAPKCache(key string) error {
	dir := m.apkCacheDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := false
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		age := m.Now().Sub(info.ModTime())
		valid := info.Mode().IsRegular() && strings.HasSuffix(entry.Name(), ".apk") && age >= 0 && age < apkCacheTTL
		if !kept && valid && (key == "" || entry.Name() == key) {
			kept = true
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func cachedAPKMatches(ctx context.Context, path string, v Manifest) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != v.Size {
		return false, err
	}
	hash, expected := v.downloadDigest("apk")
	n, err := io.Copy(hash, io.LimitReader(f, v.Size+1))
	if err != nil || ctx.Err() != nil {
		return false, errors.Join(err, ctx.Err())
	}
	return n == v.Size && strings.EqualFold(fmt.Sprintf("%x", hash.Sum(nil)), expected), nil
}

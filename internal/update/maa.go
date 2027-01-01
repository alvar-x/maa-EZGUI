package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/sequence"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func (m *Manager) root() string { return filepath.Join(m.DataDir, "maa") }
func (m *Manager) current() (string, error) {
	return maa.NewCLIExecutor(maa.CLIConfig{BundleRoot: m.root()}).ActiveBundleID(context.Background())
}
func (m *Manager) version(ctx context.Context, id string) string {
	if id == "system" {
		return m.systemCoreVersion(ctx, false)
	}
	if c, err := m.Store.UpdateByID(ctx, id); err == nil {
		return c.Version
	}
	return id
}
func (m *Manager) validRelease(id string) bool {
	if id == "system" {
		return true
	}
	if !filepath.IsLocal(id) || id == "." || id != filepath.Base(id) {
		return false
	}
	return validBundle(filepath.Join(m.root(), "releases", id))
}

func validBundle(dir string) bool {
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return false
	}
	// Explicitly Lstat intermediate directories first so symlinked bin/ or data/ cannot escape dir.
	for _, name := range []string{"bin", "data", "bin/maa", "manifest.json", "data/lib", "data/resource", "cache"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		switch name {
		case "bin/maa":
			if !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
				return false
			}
		case "manifest.json":
			if !info.Mode().IsRegular() {
				return false
			}
		default:
			if !info.IsDir() {
				return false
			}
		}
	}
	return true
}
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (m *Manager) swap(id string) error {
	if !m.validRelease(id) {
		return errors.New("MAA 版本不完整")
	}
	link := filepath.Join(m.root(), "current")
	next := link + ".new"
	_ = os.Remove(next)
	if id == "system" {
		// The unmanaged executor is selected by absence of current.
		if err := os.Rename(link, next); err != nil {
			return err
		}
		defer os.Remove(next)
	} else {
		if err := os.Symlink(filepath.Join("releases", id), next); err != nil {
			return err
		}
		if err := os.Rename(next, link); err != nil {
			return err
		}
	}
	if err := syncDir(m.root()); err != nil {
		return err
	}
	if active, err := m.current(); err != nil || active != id {
		return errors.New("MAA 切换后校验失败")
	}
	return nil
}

func unpack(ctx context.Context, archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	r := tar.NewReader(gz)
	remaining := int64(8 << 30)
	for count := 0; count < 100000; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := r.Next()
		if err == io.EOF {
			return syncDir(dir)
		}
		if err != nil {
			return err
		}
		if !filepath.IsLocal(h.Name) || h.Size < 0 || h.Size > remaining {
			return errors.New("unsafe MAA archive entry")
		}
		remaining -= h.Size
		name := filepath.Join(dir, h.Name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(name, 0700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
				return err
			}
			mode := os.FileMode(0600)
			if filepath.Clean(h.Name) == "bin/maa" {
				mode = 0700
			}
			file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.CopyN(file, r, h.Size)
			if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
				return err
			}
		default:
			return errors.New("MAA archive links and special files forbidden")
		}
	}
	return errors.New("too many MAA files")
}

// Use a private releases/ view so CLIExecutor can pin the candidate without
// changing the live current link, even while an existing run uses it.
func (m *Manager) stage(ctx context.Context, c *store.UpdateCandidate, v Manifest) error {
	staging := filepath.Join(m.root(), "staging")
	dir := filepath.Join(staging, c.ID)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	succeeded := false
	defer func() {
		if !succeeded {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := m.transition(ctx, c, "downloading"); err != nil {
		return err
	}
	if v.Mode == officialCLI {
		if err := m.stageOfficial(ctx, dir, v); err != nil {
			return err
		}
	} else {
		archive := dir + ".tgz"
		if err := os.Remove(archive); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		defer func() { _ = os.Remove(archive) }()
		if err := m.download(ctx, "maa", v, archive); err != nil {
			return err
		}
		if err := m.transition(ctx, c, "verifying"); err != nil {
			return err
		}
		if err := unpack(ctx, archive, dir); err != nil {
			return err
		}
	}
	if !validBundle(dir) {
		return errors.New("不完整的 MAA Bundle")
	}
	if v.Mode == officialCLI {
		if err := m.transition(ctx, c, "verifying"); err != nil {
			return err
		}
		if err := maa.ValidateHotUpdateCache(filepath.Join(dir, "cache")); err != nil {
			return err
		}
	}
	view, err := os.MkdirTemp(staging, "check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(view)
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	// A managed DryRun resolves current with strict releases containment.
	// Point the private releases directory at staging, keeping both paths canonical.
	if err := os.Symlink(filepath.Dir(abs), filepath.Join(view, "releases")); err != nil {
		return err
	}
	if err := os.Symlink(filepath.Join("releases", c.ID), filepath.Join(view, "current")); err != nil {
		return err
	}
	tasks, err := m.Store.ListSingleTasks(ctx, false)
	if err != nil {
		return err
	}
	active, err := sequence.NewEngine(m.Store, m.Tasks, nil).ActiveTasks(ctx)
	if err != nil {
		return err
	}
	queued, err := m.Store.QueuedSnapshots(ctx)
	if err != nil {
		return err
	}
	cli := maa.NewCLIExecutor(maa.CLIConfig{BundleRoot: view, ADBAddress: m.ADBAddr, UserFilesDir: filepath.Join(m.DataDir, "maa-files")})
	seen := make(map[[sha256.Size]byte]bool)
	check := func(name, toml string) error {
		hash := sha256.Sum256([]byte(toml))
		if seen[hash] {
			return nil
		}
		seen[hash] = true
		runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if _, err := cli.DryRun(runCtx, toml); err != nil {
			return fmt.Errorf("任务 %s 预检失败: %w", name, err)
		}
		return nil
	}
	for _, t := range append(tasks, active...) {
		snap, _, _, err := m.Tasks.FreezeTask(t)
		if err != nil {
			return err
		}
		if err := check(t.Name, snap.Compiled.TOML); err != nil {
			return err
		}
	}
	for _, snap := range queued {
		if snap.Compiled == nil {
			compiled, err := m.Tasks.Compiler().CompileSnapshot(snap)
			if err != nil {
				return err
			}
			snap.Compiled = &compiled
		}
		if err := check(snap.TaskName, snap.Compiled.TOML); err != nil {
			return err
		}
	}
	// With no tasks, still validate the candidate's frozen resources.
	if len(seen) == 0 {
		mirror, err := maa.NewFrozenMirror(dir)
		if err != nil {
			return err
		}
		mirror.Close()
	}
	if err := m.transition(ctx, c, "ready"); err != nil {
		return err
	}
	succeeded = true
	return nil
}

func (m *Manager) activate(ctx context.Context, c *store.UpdateCandidate, v Manifest) error {
	current, err := m.current()
	if err != nil {
		return err
	}
	if current == c.ID {
		return m.transition(ctx, c, "active")
	}
	dir := filepath.Join(m.root(), "staging", c.ID)
	if c.Status != "ready" || !validBundle(dir) && !m.validRelease(c.ID) {
		if err := m.stage(ctx, c, v); err != nil {
			return err
		}
	}
	release, err := m.Coordinator.AcquireUpdateSlot(ctx, "maa")
	if err != nil {
		return err
	}
	defer release()
	releases := filepath.Join(m.root(), "releases")
	if err := os.MkdirAll(releases, 0700); err != nil {
		return err
	}
	if validBundle(dir) {
		// A rejected release may be manually retried. Always promote the exact
		// files that passed the latest preflight, never an old directory.
		dest := filepath.Join(releases, c.ID)
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
		if err := os.Rename(dir, dest); err != nil {
			return err
		}
		if err := syncDir(releases); err != nil {
			return err
		}
	}
	c.PreviousID = current
	if err := m.transition(ctx, c, "activating"); err != nil {
		return err
	}
	if err := m.swap(c.ID); err != nil {
		if active, _ := m.current(); active != c.ID {
			c.Status = "failed"
		}
		return err
	}
	if err := m.transition(context.WithoutCancel(ctx), c, "active"); err != nil {
		return err
	}
	return m.prune(c.ID, current)
}

func (m *Manager) prune(keep ...string) error {
	dir := filepath.Join(m.root(), "releases")
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range files {
		if entry.IsDir() && !slices.Contains(keep, entry.Name()) && strings.HasPrefix(entry.Name(), "upd-") {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) markRejected(ctx context.Context, c *store.UpdateCandidate) error {
	var skip []string
	m.read(ctx, "update.skipped_versions", &skip)
	if !slices.Contains(skip, c.IdentityHash) {
		skip = append(skip, c.IdentityHash)
	}
	if err := m.write(ctx, "update.skipped_versions", skip); err != nil {
		return err
	}
	if err := m.transition(ctx, c, "rolled_back"); err != nil {
		return err
	}
	return m.write(ctx, "update.rollback", "")
}

func (m *Manager) Rollback(ctx context.Context) error {
	if !m.mu.TryLock() {
		return store.ErrConflict
	}
	defer m.mu.Unlock()
	id, err := m.current()
	if err != nil {
		return err
	}
	c, err := m.Store.UpdateByID(ctx, id)
	if err != nil || !m.validRelease(c.PreviousID) {
		return store.ErrConflict
	}
	release, err := m.Coordinator.AcquireUpdateSlot(ctx, "maa")
	if err != nil {
		return err
	}
	defer release()
	if err = m.write(ctx, "update.rollback", id); err != nil {
		return err
	}
	if err = m.swap(c.PreviousID); err != nil {
		return err
	}
	return m.markRejected(context.WithoutCancel(ctx), &c)
}

func (m *Manager) Reconcile(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.DataDir == "" {
		return errors.New("missing update data dir")
	}
	if err := m.pruneAPKCache(""); err != nil {
		return err
	}
	m.rescueStagingDownloadCache(ctx)
	for _, dir := range []string{filepath.Join(m.root(), "staging"), filepath.Join(m.DataDir, "apk-staging")} {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(m.root(), "current.new")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	active, err := m.current()
	if err != nil {
		return err
	}
	var rejected string
	m.read(ctx, "update.rollback", &rejected)
	if rejected != "" {
		c, err := m.Store.UpdateByID(ctx, rejected)
		if err != nil {
			return err
		}
		if active == c.PreviousID {
			if err := m.markRejected(ctx, &c); err != nil {
				return err
			}
		} else if err := m.write(ctx, "update.rollback", ""); err != nil {
			return err
		}
	}
	keep := []string{active}
	if c, err := m.Store.UpdateByID(ctx, active); err == nil {
		keep = append(keep, c.PreviousID)
	}
	for _, kind := range []string{"maa", "apk"} {
		c, err := m.Store.LatestUpdate(ctx, kind)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		switch c.Status {
		case "ready":
			if !m.validRelease(c.ID) {
				if err := m.transition(ctx, &c, "observing"); err != nil {
					return err
				}
			}
		case "activating":
			status := "ready"
			if active == c.ID {
				status = "active"
			}
			if err := m.transition(ctx, &c, status); err != nil {
				return err
			}
		case "streaming", "downloading", "verifying", "installing", "discovered":
			if err := m.transition(ctx, &c, "observing"); err != nil {
				return err
			}
		}
		if kind == "maa" && c.Status == "ready" {
			keep = append(keep, c.ID)
		}
	}
	return m.prune(keep...)
}

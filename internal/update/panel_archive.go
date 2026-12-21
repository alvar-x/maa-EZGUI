package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Publish only a fully validated pair of files. Temporary downloads and
// rejected binaries never occupy the helper's version directory.
func (m *Manager) stagePanel(ctx context.Context, v Manifest) error {
	if !panelVersionPattern.MatchString(v.Version) || m.DataDir == "" {
		return errors.New("无效的面板暂存路径")
	}
	parent := m.DataDir
	for _, name := range []string{"updates", "panel"} {
		parent = filepath.Join(parent, name)
		if err := os.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
			return errors.New("面板暂存目录无效")
		}
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp, err := os.MkdirTemp(parent, ".download-")
	if err != nil {
		return err
	}
	defer root.RemoveAll(filepath.Base(tmp))
	archive := filepath.Join(tmp, panelAsset)
	if err = m.download(ctx, "panel", v, archive); err != nil {
		return err
	}
	m.clearProgress(ctx, "panel")
	m.setPanel(ctx, "verifying", "")
	if err = extractPanel(archive, tmp); err != nil {
		return err
	}
	if err = os.Remove(archive); err != nil {
		return err
	}
	if err = root.RemoveAll(v.Version); err != nil {
		return err
	}
	return root.Rename(filepath.Base(tmp), v.Version)
}

func extractPanel(archive, dir string) error {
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
	limited := &io.LimitedReader{R: gz, N: 2*maxPanelSize + 1}
	tr := tar.NewReader(limited)
	var digest string
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if count >= 256 || !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") || h.Size < 0 || h.Size > maxPanelSize || h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return errors.New("面板压缩包包含不安全的条目")
		}
		if name != "maa-ezgui" {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Name != name || digest != "" {
			return errors.New("面板二进制条目无效或重复")
		}
		header := make([]byte, 4)
		if _, err = io.ReadFull(tr, header); err != nil || string(header) != "\x7fELF" {
			return errors.New("面板文件不是 ELF 二进制")
		}
		out, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, hash), io.MultiReader(bytes.NewReader(header), tr))
		if err = errors.Join(err, out.Chmod(0755), out.Sync(), out.Close()); err != nil {
			return err
		}
		digest = fmt.Sprintf("%x  maa-ezgui\n", hash.Sum(nil))
	}
	if _, err = io.Copy(io.Discard, limited); err != nil {
		return err
	}
	if limited.N == 0 || digest == "" {
		return errors.New("面板压缩包过大或缺少二进制")
	}
	return os.WriteFile(filepath.Join(dir, "maa-ezgui.sha256"), []byte(digest), 0600)
}

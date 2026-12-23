package update

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

const MaxAPKUploadBytes int64 = 4 << 30

var ErrAPKTooLarge = errors.New("APK 文件不能超过 4 GiB")

// UploadAPK takes a single raw file. The client filename is never used as a
// path. The update mutex bounds staging space without reserving the device
// during a potentially long transfer.
func (m *Manager) UploadAPK(ctx context.Context, name string, size int64, input io.Reader) (err error) {
	if !strings.EqualFold(filepath.Ext(name), ".apk") || strings.ContainsAny(name, "/\\\x00") || len(name) <= 4 {
		return errors.New("请选择 .apk 文件")
	}
	if size > MaxAPKUploadBytes {
		return ErrAPKTooLarge
	}
	if !m.mu.TryLock() {
		return store.ErrConflict
	}
	defer m.mu.Unlock()
	if verifier, ok := m.Verifier.(interface{ Ready() error }); ok {
		if err := verifier.Ready(); err != nil {
			return err
		}
	}

	dir := filepath.Join(m.DataDir, "apk-staging")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	limit := MaxAPKUploadBytes
	if size >= 0 {
		limit = size
	}
	if err := checkAPKSpace(dir, limit); err != nil {
		return err
	}
	body := bufio.NewReader(input)
	if magic, e := body.Peek(4); e != nil || string(magic) != "PK\x03\x04" {
		return errors.New("无效的 APK 文件头")
	}

	file, err := os.CreateTemp(dir, "upload-*.apk")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
	n, copyErr := io.Copy(file, io.LimitReader(body, limit+1))
	if err := errors.Join(copyErr, file.Close(), ctx.Err()); err != nil {
		return err
	}
	if n > MaxAPKUploadBytes {
		return ErrAPKTooLarge
	}
	if size >= 0 && n != size {
		return errors.New("APK 上传大小不匹配")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	defer m.clearProgress(context.WithoutCancel(ctx), "apk")
	p := calcProgress("verifying", n, n, 0)
	m.setProgress(ctx, "apk", &p)
	info, err := m.Verifier.Verify(ctx, file.Name())
	if err != nil {
		return err
	}
	if info.Package != PackageName || !info.ARM64 || info.VersionCode <= 0 {
		return errors.New("APK 包名、ABI 或版本不匹配")
	}
	if err := m.installVerified(ctx, nil, info, n, file.Name(), true); err != nil {
		return err
	}
	return os.RemoveAll(m.apkCacheDir())
}

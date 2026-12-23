package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

// SimUpdateSource supplies deterministic, isolated fixtures without an external
// network, Android tools, or a live MAA installation.
type SimUpdateSource struct {
	Version     string
	VersionCode int64
}

func (s *SimUpdateSource) payload(kind string) []byte {
	if kind == "apk" {
		code := s.VersionCode
		if code == 0 {
			code = 2
		}
		b, _ := json.Marshal(APKInfo{PackageName, code, true})
		return b
	}
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, f := range []struct{ name, data string }{
		{"bin/maa", "#!/bin/sh\nset -eu\ntest \"$6\" = --dry-run\ngrep -q 'auto_update = false' \"$MAA_CONFIG_DIR/cli.toml\"\ntest -s \"$3\"\n"},
		{"manifest.json", "{}"}, {"data/lib/core", s.Version}, {"data/resource/tasks.json", "{}"}, {"cache/resource/tasks/tasks.json", "{}"},
	} {
		_ = w.WriteHeader(&tar.Header{Name: f.name, Mode: 0600, Size: int64(len(f.data))})
		_, _ = io.WriteString(w, f.data)
	}
	_ = w.Close()
	_ = gz.Close()
	return b.Bytes()
}
func (s *SimUpdateSource) Discover(ctx context.Context, kind string) (Manifest, error) {
	b := s.payload(kind)
	v := Manifest{Size: int64(len(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Version: s.Version, URL: "https://sim.invalid/" + kind}
	if v.Version == "" {
		v.Version = "v0.7.9-sim"
	}
	if kind == "apk" {
		v.VersionCode = s.VersionCode
		if v.VersionCode == 0 {
			v.VersionCode = 2
		}
		v.Version = fmt.Sprintf("sim-%d", v.VersionCode)
	}
	return v, ctx.Err()
}
func (s *SimUpdateSource) Open(ctx context.Context, kind string, _ Manifest) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.payload(kind))), ctx.Err()
}

type simVerifier struct{}

func (simVerifier) Verify(ctx context.Context, path string) (APKInfo, error) {
	var info APKInfo
	f, err := os.Open(path)
	if err != nil {
		return info, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 {
		return info, fmt.Errorf("无效的模拟 APK")
	}
	return info, json.Unmarshal(bytes.TrimPrefix(b, []byte("PK\x03\x04")), &info)
}

type simInstaller struct{ st *store.Store }

func (a *simInstaller) Installed(ctx context.Context) (int64, string, error) {
	code := int64(1)
	if raw, err := a.st.GetSetting(ctx, "sim.installed"); err == nil {
		_ = json.Unmarshal([]byte(raw), &code)
	}
	return code, fmt.Sprintf("sim-%d", code), ctx.Err()
}
func (*simInstaller) FreeBytes(ctx context.Context) (int64, error) { return 32 << 30, ctx.Err() }
func (a *simInstaller) Install(ctx context.Context, path string) error {
	info, err := (simVerifier{}).Verify(ctx, path)
	if err != nil {
		return err
	}
	return a.st.SetSetting(ctx, "sim.installed", fmt.Sprint(info.VersionCode))
}

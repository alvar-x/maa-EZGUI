package api

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

func TestAPKUploadAuthValidationAndInstall(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("INSTALLED", filepath.Join(dir, "installed"))
	pin := strings.Repeat("a", 64)
	t.Setenv("PIN", pin)
	t.Setenv("CODE", "42")
	for tool, script := range map[string]string{
		"apksigner": `echo "Signer #1 certificate SHA-256 digest: $PIN"`,
		"aapt":      `echo "package: name='com.hypergryph.arknights.bilibili' versionCode='$CODE'"`,
		"adb": `[ "$1 $2" = "-s 127.0.0.1:5555" ] || exit 1
shift 2
case "$*" in
'shell dumpsys package com.hypergryph.arknights.bilibili') if [ -f "$INSTALLED" ]; then echo 'versionCode=42 versionName=local'; fi;;
'shell pm list packages') echo package:android;;
'shell df -k /data') echo '/data 0 0 10000000';;
'install -r '*) [ -f "$3" ] || exit 1; echo ok >> "$INSTALLED"; echo Success;;
*) exit 1;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	var apk bytes.Buffer
	z := zip.NewWriter(&apk)
	for _, name := range []string{"AndroidManifest.xml", "lib/arm64-v8a/game.so"} {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("data")); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	coord := &stubCoordinator{}
	m := update.New(update.Config{Store: st, Coordinator: coord, Device: device.NewSimAdapter(device.SimConfig{}), DataDir: dir, CertSHA256: pin})
	s, err := NewServer(ServerConfig{Store: st, Coordinator: coord, Updates: m})
	if err != nil {
		t.Fatal(err)
	}
	const endpoint = "/api/v1/updates/apk/upload"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", endpoint, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	if _, err := s.auth.IssueSession(t.Context(), w, httptest.NewRequest("POST", endpoint, nil)); err != nil {
		t.Fatal(err)
	}
	cookie := w.Result().Cookies()[0]
	upload := func(name string, data []byte, size int64, status int, expected string) {
		t.Helper()
		r := httptest.NewRequest("POST", endpoint, bytes.NewReader(data))
		r.ContentLength = size
		r.AddCookie(cookie)
		r.Header.Set("X-APK-Filename", name)
		r.Header.Set("Content-Type", "application/octet-stream")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), expected) {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
		if files, err := os.ReadDir(filepath.Join(dir, "apk-staging")); len(files) != 0 || err != nil && !os.IsNotExist(err) {
			t.Fatalf("staging leaked %v %v", files, err)
		}
	}
	if maxDeviceUploadBytes != 256<<20 {
		t.Fatal("ordinary file upload limit changed")
	}
	size := int64(apk.Len())
	upload("a.zip", nil, 0, 400, ".apk")
	upload("..%2Fa.apk", nil, 0, 400, ".apk")
	upload("a.apk", nil, update.MaxAPKUploadBytes+1, 413, "4 GiB")
	upload("a.apk", []byte("fake"), 4, 400, "文件头")
	upload("a.apk", apk.Bytes(), size+1, 400, "大小")
	t.Setenv("PIN", strings.Repeat("b", 64))
	upload("a.apk", apk.Bytes(), size, 400, "证书不匹配")
	if _, err := os.Stat(os.Getenv("INSTALLED")); !os.IsNotExist(err) {
		t.Fatal("installed invalid APK")
	}
	t.Setenv("PIN", pin)
	upload("%E6%96%B9%E8%88%9F.APK", apk.Bytes(), size, 200, `"installedVersionCode":42`)
	t.Setenv("CODE", "41")
	upload("a.apk", apk.Bytes(), size, 400, "必须高于")
	if data, err := os.ReadFile(os.Getenv("INSTALLED")); err != nil || string(data) != "ok\n" {
		t.Fatal(string(data), err)
	}
}

package maa

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

type FrozenMirror struct {
	URL      string
	HasFiles bool
	server   *http.Server
}

type frozenFile struct {
	data []byte
	etag string
}

func cacheFiles() map[string]string {
	files := map[string]string{"gui/StageActivityV2.json": "StageActivityV2.json"}
	for _, target := range []string{"", "platform_diff/iOS/resource/", "global/YoStarEN/resource/", "global/YoStarJP/resource/", "global/YoStarKR/resource/", "global/txwy/resource/"} {
		files["resource/"+target+"tasks.json"] = "resource/" + target + "tasks/tasks.json"
	}
	return files
}

// ValidateHotUpdateCache requires every mirror file for a fresh CLI install.
// Older custom bundles may intentionally contain only a subset.
func ValidateHotUpdateCache(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, path := range cacheFiles() {
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("invalid hot-update file: %s", path)
		}
	}
	return nil
}

func NewFrozenMirror(bundleDir string) (*FrozenMirror, error) {
	root, err := os.OpenRoot(bundleDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := root.ReadFile("manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest struct {
		HotUpdate map[string]string `json:"hot_update"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	if manifest.HotUpdate == nil {
		return cacheMirror(root.FS(), "cache/")
	}
	return startMirror(root.FS(), manifest.HotUpdate, true)
}

func cacheMirror(root fs.FS, prefix string) (*FrozenMirror, error) {
	files := cacheFiles()
	for route, path := range files {
		files[route] = prefix + path
	}
	return startMirror(root, files, false)
}

func startMirror(root fs.FS, files map[string]string, required bool) (*FrozenMirror, error) {
	pinned := make(map[string]frozenFile, len(files))
	for route, path := range files {
		route = strings.TrimPrefix(route, "/")
		if !fs.ValidPath(route) || route == "." || !fs.ValidPath(path) {
			return nil, errors.New("invalid frozen path")
		}
		data, err := fs.ReadFile(root, path)
		if !required && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pinned["/"+route] = frozenFile{data, fmt.Sprintf(`"%x"`, sha256.Sum256(data))}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	handler := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		file, ok := pinned[request.URL.Path]
		if !ok || request.URL.IsAbs() {
			http.NotFound(response, request)
			return
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			response.WriteHeader(http.StatusForbidden)
			return
		}
		response.Header().Set("ETag", file.etag)
		response.Header().Set("Content-Type", "application/json")
		http.ServeContent(response, request, request.URL.Path, time.Time{}, bytes.NewReader(file.data))
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second}
	go server.Serve(listener)
	return &FrozenMirror{URL: "http://" + listener.Addr().String(), HasFiles: len(pinned) > 0, server: server}, nil
}

func (mirror *FrozenMirror) Close() error { return mirror.server.Close() }

package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

const maxDeviceUploadBytes = 256 << 20 // 256 MiB

func (s *Server) handleShutdownVM(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Coordinator.ShutdownVM(r.Context()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deviceState": "off"})
}

func (s *Server) handleLaunchGameOnDevice(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Coordinator.LaunchGameOnDevice(r.Context()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSendKeyEvent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	body.Key = strings.TrimSpace(body.Key)
	if err := s.cfg.Coordinator.SendKeyEvent(r.Context(), body.Key); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": body.Key})
}

func (s *Server) handleSetPowerPolicy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Policy domain.PowerPolicy `json:"policy"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	switch body.Policy {
	case domain.PowerPolicyScreenIdle10m, domain.PowerPolicyPanelActive, domain.PowerPolicyAlwaysOn:
	default:
		writeError(w, http.StatusBadRequest, errors.New("不支持的启动策略"))
		return
	}
	if err := s.cfg.Coordinator.SetPowerPolicy(r.Context(), body.Policy); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"powerPolicy": body.Policy,
		"keepAlive":   body.Policy == domain.PowerPolicyAlwaysOn,
	})
}

func (s *Server) handleGetVolume(w http.ResponseWriter, r *http.Request) {
	vol, err := s.cfg.Coordinator.GetVolume(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vol)
}

func (s *Server) handleAdjustVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
		Level  *int   `json:"level"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	vol, err := s.cfg.Coordinator.AdjustVolume(r.Context(), body.Action, body.Level)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vol)
}

func (s *Server) handleListDeviceFiles(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	clean, err := device.SanitizeAndroidPath(dir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	files, err := s.cfg.Coordinator.ListDeviceFiles(r.Context(), clean)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dir":   clean,
		"files": files,
	})
}

func (s *Server) handleUploadDeviceFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxDeviceUploadBytes)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("上传表单解析失败或超过 256MB 限制"))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	targetDir, err := device.SanitizeAndroidPath(r.FormValue("dir"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("未选择上传文件"))
		return
	}
	defer file.Close()

	baseName := filepath.Base(strings.TrimSpace(header.Filename))
	if baseName == "" || baseName == "." || baseName == ".." || strings.ContainsAny(baseName, `/\`) {
		writeError(w, http.StatusBadRequest, errors.New("文件名无效"))
		return
	}
	remotePath, err := device.SanitizeAndroidPath(path.Join(targetDir, baseName))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	if remotePath == targetDir || remotePath == "/sdcard" {
		writeError(w, http.StatusBadRequest, errors.New("文件名无效"))
		return
	}

	tmp, err := os.CreateTemp("", "maa-push-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	n, copyErr := io.Copy(tmp, file)
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		writeError(w, http.StatusInternalServerError, errors.New("暂存上传文件失败"))
		return
	}

	if err := s.cfg.Coordinator.PushDeviceFile(r.Context(), tmpPath, remotePath); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"path": remotePath,
		"size": n,
	})
}

func (s *Server) handleDownloadDeviceFile(w http.ResponseWriter, r *http.Request) {
	remotePath, err := device.SanitizeAndroidPath(r.URL.Query().Get("path"))
	if err != nil || remotePath == "/sdcard" {
		writeError(w, http.StatusBadRequest, errors.New("请指定 /sdcard 下的有效文件路径"))
		return
	}

	tmp, err := os.CreateTemp("", "maa-pull-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	if err := s.cfg.Coordinator.PullDeviceFile(r.Context(), remotePath, tmpPath); err != nil {
		writeDomainError(w, err)
		return
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer f.Close()

	fileName := path.Base(remotePath)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(fileName, `"`, "_")))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, f)
}

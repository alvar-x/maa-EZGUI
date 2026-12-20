package api

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type maaFileScopeSpec struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	RelativeDir   string   `json:"relativeDir"`
	Description   string   `json:"description"`
	UsageHint     string   `json:"usageHint"`
	AllowedExts   []string `json:"allowedExts"`
	MaxBytes      int64    `json:"maxBytes"`
	UseRelForTask bool     `json:"-"`
}

type maaFileEntry struct {
	Name      string `json:"name"`
	RelPath   string `json:"relPath"`
	UsagePath string `json:"usagePath"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size"`
	ModTime   int64  `json:"modTime"`
}

var maaFileScopes = []maaFileScopeSpec{
	{
		ID:            "infrast",
		Label:         "基建自定义排班",
		RelativeDir:   "$MAA_CONFIG_DIR/infrast",
		Description:   "用于「基建换班」模式 10000 自定义排班 JSON（仅允许 .json）",
		UsageHint:     "在基建换班参数中直接填写相对路径（如 normal.json）",
		AllowedExts:   []string{".json"},
		MaxBytes:      10 << 20, // 10 MiB
		UseRelForTask: true,
	},
	{
		ID:          "copilot",
		Label:       "自动抄作业",
		RelativeDir: "$MAA_CONFIG_DIR/copilot",
		Description: "用于「自动抄作业 / 保全派驻 / 悖论模拟」作业文件（仅允许 .json）",
		UsageHint:   "点击「复制路径」可直接粘贴到抄作业任务的作业 JSON 路径栏",
		AllowedExts: []string{".json"},
		MaxBytes:    10 << 20, // 10 MiB
	},
	{
		ID:          "tasks",
		Label:       "自定义任务配置",
		RelativeDir: "$MAA_CONFIG_DIR/tasks",
		Description: "用于自定义任务模板与参数配置文件（.json / .toml / .yaml / .yml）",
		UsageHint:   "点击「复制路径」获取服务端托管路径",
		AllowedExts: []string{".json", ".toml", ".yaml", ".yml"},
		MaxBytes:    10 << 20, // 10 MiB
	},
	{
		ID:          "videos",
		Label:       "视频识别素材",
		RelativeDir: "$MAA_CONFIG_DIR/videos",
		Description: "用于「视频识别」任务的本地录像文件（.mp4 / .mkv / .mov / .webm / .avi）",
		UsageHint:   "点击「复制路径」可直接粘贴到视频识别任务的视频路径栏",
		AllowedExts: []string{".mp4", ".mkv", ".mov", ".webm", ".avi"},
		MaxBytes:    200 << 20, // 200 MiB
	},
}

func findMAAScope(id string) (maaFileScopeSpec, bool) {
	if id == "" {
		return maaFileScopes[0], true
	}
	for _, spec := range maaFileScopes {
		if spec.ID == id {
			return spec, true
		}
	}
	return maaFileScopeSpec{}, false
}

func (s *Server) resolveMAAScopeRoot(scopeID string) (maaFileScopeSpec, *os.Root, error) {
	spec, ok := findMAAScope(scopeID)
	if !ok {
		return maaFileScopeSpec{}, nil, errors.New("不支持的 MAA 安全目录分区")
	}
	base := strings.TrimSpace(s.cfg.MAAFilesDir)
	if base == "" {
		return maaFileScopeSpec{}, nil, errors.New("服务端未配置 MAA 文件托管目录")
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return maaFileScopeSpec{}, nil, err
	}
	if err := os.MkdirAll(absBase, 0o750); err != nil {
		return spec, nil, err
	}
	baseRoot, err := os.OpenRoot(absBase)
	if err != nil {
		return spec, nil, err
	}
	defer baseRoot.Close()
	if err := baseRoot.Mkdir(spec.ID, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
		return spec, nil, err
	}
	// A relative symlink to a sibling scope would still be inside baseRoot.
	// Require the opened directory to be the actual entry we inspected.
	info, err := baseRoot.Lstat(spec.ID)
	if err != nil || !info.IsDir() {
		return spec, nil, errors.New("MAA 分区必须是普通目录")
	}
	root, err := baseRoot.OpenRoot(spec.ID)
	if err != nil {
		return spec, nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return spec, nil, errors.New("MAA 分区目录已变更")
	}
	return spec, root, nil
}

func sanitizeMAARelativePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "." || raw == "/" {
		return "", nil
	}
	if strings.ContainsAny(raw, "\x00\r\n\\`$;|&<>:*?\"") {
		return "", errors.New("路径包含非法字符")
	}
	raw = strings.TrimPrefix(raw, "/")
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == "" {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", errors.New("禁止目录穿越")
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", errors.New("路径包含隐藏或非法段")
		}
	}
	return cleaned, nil
}

// Reject even in-scope symlinks. All subsequent operations still use the
// root handle so a concurrent path replacement cannot escape the scope.
func resolveMAATargetPath(scopeRoot *os.Root, rel string) (string, error) {
	if rel == "" {
		return ".", nil
	}
	var cur string
	for _, seg := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, seg)
		info, err := scopeRoot.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("禁止访问符号链接")
		}
	}
	return filepath.FromSlash(rel), nil
}

func validateMAAFileExtension(spec maaFileScopeSpec, fileName string) error {
	ext := strings.ToLower(filepath.Ext(fileName))
	if !slices.Contains(spec.AllowedExts, ext) {
		return fmt.Errorf("该目录仅允许上传 %s 文件", strings.Join(spec.AllowedExts, " / "))
	}
	return nil
}

func validateMAAJSONContent(raw []byte) error {
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return errors.New("文件内容必须是合法的 UTF-8 JSON")
	}
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return errors.New("文件内容不是合法的 JSON 对象")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("JSON 文件包含多余内容")
	}
	return nil
}

func makeMAAUsagePath(spec maaFileScopeSpec, scopeRoot, relPath string) string {
	if spec.UseRelForTask {
		return relPath
	}
	return filepath.Join(scopeRoot, filepath.FromSlash(relPath))
}

func (s *Server) handleListMAAFiles(w http.ResponseWriter, r *http.Request) {
	spec, scopeRoot, err := s.resolveMAAScopeRoot(r.URL.Query().Get("scope"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	defer scopeRoot.Close()
	relDir, err := sanitizeMAARelativePath(r.URL.Query().Get("dir"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	targetDir, err := resolveMAATargetPath(scopeRoot, relDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	dirEntries, err := fs.ReadDir(scopeRoot.FS(), filepath.ToSlash(targetDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, errors.New("目录不存在"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	files := make([]maaFileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if strings.HasPrefix(name, ".") || de.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := scopeRoot.Lstat(filepath.Join(targetDir, name))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		rel := name
		if relDir != "" {
			rel = path.Join(relDir, name)
		}
		files = append(files, maaFileEntry{
			Name:      name,
			RelPath:   rel,
			UsagePath: makeMAAUsagePath(spec, scopeRoot.Name(), rel),
			IsDir:     info.IsDir(),
			Size:      info.Size(),
			ModTime:   info.ModTime().UnixMilli(),
		})
	}
	slices.SortFunc(files, func(a, b maaFileEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"scopes": maaFileScopes,
		"scope":  spec.ID,
		"dir":    relDir,
		"files":  files,
	})
}

func (s *Server) handleUploadMAAFile(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	maxMultipart := int64(202 << 20) // Older clients send scope only in the form.
	if scope != "" {
		spec, ok := findMAAScope(scope)
		if !ok {
			writeError(w, http.StatusBadRequest, errors.New("不支持的 MAA 安全目录分区"))
			return
		}
		maxMultipart = spec.MaxBytes + (2 << 20)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMultipart)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, http.StatusRequestEntityTooLarge, errors.New("上传表单超出大小限制"))
			return
		}
		writeError(w, http.StatusBadRequest, errors.New("上传表单解析失败或超出大小限制"))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	if formScope := r.PostFormValue("scope"); scope == "" {
		scope = formScope
	} else if formScope != "" && formScope != scope {
		writeError(w, http.StatusBadRequest, errors.New("MAA 分区不一致"))
		return
	}
	spec, scopeRoot, err := s.resolveMAAScopeRoot(scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	defer scopeRoot.Close()
	relDir, err := sanitizeMAARelativePath(r.FormValue("dir"))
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

	baseName := strings.TrimSpace(filepath.Base(header.Filename))
	if baseName == "" || baseName == "." || baseName == ".." || strings.HasPrefix(baseName, ".") {
		writeError(w, http.StatusBadRequest, errors.New("文件名无效"))
		return
	}
	if err := validateMAAFileExtension(spec, baseName); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	relFile := baseName
	if relDir != "" {
		relFile = path.Join(relDir, baseName)
	}
	relFile, err = sanitizeMAARelativePath(relFile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	targetDir, err := resolveMAATargetPath(scopeRoot, relDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := scopeRoot.MkdirAll(targetDir, 0o750); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	destPath, err := resolveMAATargetPath(scopeRoot, relFile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if info, err := scopeRoot.Lstat(destPath); err == nil && info.IsDir() {
		writeError(w, http.StatusConflict, errors.New("同名目录已存在，无法覆盖"))
		return
	}

	var src io.Reader = io.LimitReader(file, spec.MaxBytes+1)
	if strings.EqualFold(filepath.Ext(baseName), ".json") {
		raw, readErr := io.ReadAll(src)
		if readErr != nil {
			writeError(w, http.StatusBadRequest, errors.New("读取上传文件失败"))
			return
		}
		if int64(len(raw)) > spec.MaxBytes {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("文件超过该分区大小上限（最大 %d MB）", spec.MaxBytes>>20))
			return
		}
		if err := validateMAAJSONContent(raw); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		src = bytes.NewReader(raw)
	}

	dir, err := scopeRoot.OpenRoot(targetDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer dir.Close()
	tmpPath := ".upload-" + rand.Text()
	tmp, err := dir.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = dir.Remove(tmpPath)
		}
	}()

	written, copyErr := io.Copy(tmp, src)
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil {
		writeError(w, http.StatusInternalServerError, errors.New("写入上传文件失败"))
		return
	}
	if written > spec.MaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("文件超过该分区大小上限（最大 %d MB）", spec.MaxBytes>>20))
		return
	}
	if err := dir.Rename(tmpPath, baseName); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cleanupTmp = false

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"scope":     spec.ID,
		"name":      baseName,
		"relPath":   relFile,
		"usagePath": makeMAAUsagePath(spec, scopeRoot.Name(), relFile),
		"size":      written,
	})
}

func (s *Server) handleDownloadMAAFile(w http.ResponseWriter, r *http.Request) {
	_, scopeRoot, err := s.resolveMAAScopeRoot(r.URL.Query().Get("scope"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	defer scopeRoot.Close()
	relFile, err := sanitizeMAARelativePath(r.URL.Query().Get("path"))
	if err != nil || relFile == "" {
		writeError(w, http.StatusBadRequest, errors.New("请指定有效的文件路径"))
		return
	}
	targetPath, err := resolveMAATargetPath(scopeRoot, relFile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	info, err := scopeRoot.Lstat(targetPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, errors.New("文件不存在"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !info.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, errors.New("只能下载普通文件"))
		return
	}
	f, err := scopeRoot.Open(targetPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		writeError(w, http.StatusBadRequest, errors.New("文件已变更"))
		return
	}

	fileName := path.Base(relFile)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(fileName, `"`, "_")))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, f)
}

func (s *Server) handleDeleteMAAFile(w http.ResponseWriter, r *http.Request) {
	_, scopeRoot, err := s.resolveMAAScopeRoot(r.URL.Query().Get("scope"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	defer scopeRoot.Close()
	relPath, err := sanitizeMAARelativePath(r.URL.Query().Get("path"))
	if err != nil || relPath == "" {
		writeError(w, http.StatusBadRequest, errors.New("请指定要删除的文件或空目录"))
		return
	}
	targetPath, err := resolveMAATargetPath(scopeRoot, relPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if _, err := scopeRoot.Lstat(targetPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, errors.New("文件不存在"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := scopeRoot.Remove(targetPath); err != nil {
		writeError(w, http.StatusConflict, errors.New("删除失败（如为目录请先清空其中文件）"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMkdirMAAFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope string `json:"scope"`
		Dir   string `json:"dir"`
		Name  string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	_, scopeRoot, err := s.resolveMAAScopeRoot(body.Scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	defer scopeRoot.Close()
	relDir, err := sanitizeMAARelativePath(body.Dir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	subName := strings.TrimSpace(body.Name)
	if subName == "" || strings.Contains(subName, "/") {
		writeError(w, http.StatusBadRequest, errors.New("文件夹名称无效"))
		return
	}
	fullRel := subName
	if relDir != "" {
		fullRel = path.Join(relDir, subName)
	}
	fullRel, err = sanitizeMAARelativePath(fullRel)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	targetPath, err := resolveMAATargetPath(scopeRoot, fullRel)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := scopeRoot.Mkdir(targetPath, 0o750); err != nil {
		if errors.Is(err, os.ErrExist) {
			writeError(w, http.StatusConflict, errors.New("同名目录或文件已存在"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "relPath": fullRel})
}

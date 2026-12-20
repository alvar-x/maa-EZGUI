package device

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

const androidStorageRoot = "/sdcard"

var (
	reMediaVol = regexp.MustCompile(`volume is (\d+) in range \[(\d+)\.\.(\d+)\]`)
)

// SanitizeAndroidPath confines every file operation strictly inside /sdcard
// and rejects control characters, quotes, backslashes, or traversal attempts.
func SanitizeAndroidPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return androidStorageRoot, nil
	}
	if strings.ContainsAny(raw, "\x00\r\n'\"\\`$;|&<>") {
		return "", errors.New("路径包含非法字符")
	}
	clean := path.Clean(raw)
	if !strings.HasPrefix(clean, "/") {
		clean = path.Clean(androidStorageRoot + "/" + clean)
	}
	if clean != androidStorageRoot && !strings.HasPrefix(clean, androidStorageRoot+"/") {
		return "", errors.New("仅允许访问安卓共享存储 /sdcard 目录")
	}
	return clean, nil
}

// ---- RedroidAdapter: Volume & /sdcard File Transfer ----

func (dev *RedroidAdapter) GetVolume(ctx context.Context) (domain.VolumeState, error) {
	out, err := dev.adb(ctx, "shell", "cmd", "media_session", "volume", "--stream", "3", "--get")
	if err != nil {
		return domain.VolumeState{Level: 0, Max: 15}, err
	}
	return parseMediaVolume(out), nil
}

func (dev *RedroidAdapter) AdjustVolume(ctx context.Context, action string, level *int) (domain.VolumeState, error) {
	switch action {
	case "up":
		if _, err := dev.adb(ctx, "shell", "cmd", "media_session", "volume", "--stream", "3", "--adj", "raise"); err != nil {
			_, _ = dev.adb(ctx, "shell", "input", "keyevent", "24")
		}
	case "down":
		if _, err := dev.adb(ctx, "shell", "cmd", "media_session", "volume", "--stream", "3", "--adj", "lower"); err != nil {
			_, _ = dev.adb(ctx, "shell", "input", "keyevent", "25")
		}
	case "mute":
		cur, err := dev.GetVolume(ctx)
		if err == nil && cur.Level > 0 {
			_, _ = dev.adb(ctx, "shell", "cmd", "media_session", "volume", "--stream", "3", "--set", "0")
		} else {
			_, _ = dev.adb(ctx, "shell", "cmd", "media_session", "volume", "--stream", "3", "--set", "8")
		}
	case "set":
		if level == nil {
			return domain.VolumeState{}, errors.New("请提供目标音量值")
		}
		target := max(0, min(15, *level))
		if _, err := dev.adb(ctx, "shell", "cmd", "media_session", "volume", "--stream", "3", "--set", strconv.Itoa(target)); err != nil {
			return domain.VolumeState{}, err
		}
	default:
		return domain.VolumeState{}, fmt.Errorf("不支持的音量操作 %q", action)
	}
	return dev.GetVolume(ctx)
}

func (dev *RedroidAdapter) SendKeyEvent(ctx context.Context, key string) error {
	var code string
	switch key {
	case "home":
		code = "3" // KEYCODE_HOME
	case "back":
		code = "4" // KEYCODE_BACK
	default:
		return fmt.Errorf("不支持的按键事件 %q", key)
	}
	_, err := dev.adb(ctx, "shell", "input", "keyevent", code)
	return err
}

func parseMediaVolume(out string) domain.VolumeState {
	st := domain.VolumeState{Level: 8, Max: 15}
	if m := reMediaVol.FindStringSubmatch(out); len(m) == 4 {
		lvl, _ := strconv.Atoi(m[1])
		mx, _ := strconv.Atoi(m[3])
		if mx <= 0 {
			mx = 15
		}
		st.Level = lvl
		st.Max = mx
		st.Muted = lvl == 0
	}
	return st
}

func (dev *RedroidAdapter) ListFiles(ctx context.Context, dir string) ([]domain.DeviceFileEntry, error) {
	clean, err := SanitizeAndroidPath(dir)
	if err != nil {
		return nil, err
	}
	out, err := command(ctx, 10*time.Second, "", "adb", "-s", dev.cfg.ADBAddr, "shell", fmt.Sprintf("ls -lA '%s'", clean))
	if err != nil {
		return nil, err
	}
	return parseAndroidLS(clean, out), nil
}

func parseAndroidLS(dir, out string) []domain.DeviceFileEntry {
	entries := []domain.DeviceFileEntry{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		// Standard toybox `ls -lA` format: perms links owner group size YYYY-MM-DD HH:MM name...
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}
		perms := fields[0]
		if len(perms) == 0 {
			continue
		}
		isDir := perms[0] == 'd'
		size, _ := strconv.ParseInt(fields[4], 10, 64)
		// Name starts after fields[6] (HH:MM)
		idx := strings.Index(line, fields[6])
		name := fields[7]
		if idx >= 0 {
			rest := strings.TrimSpace(line[idx+len(fields[6]):])
			if rest != "" {
				name = rest
			}
		}
		if name == "." || name == ".." {
			continue
		}
		if perms[0] == 'l' {
			if arrow := strings.Index(name, " -> "); arrow > 0 {
				name = name[:arrow]
			}
		}
		fullPath := path.Join(dir, name)
		entries = append(entries, domain.DeviceFileEntry{
			Name:  name,
			Path:  fullPath,
			IsDir: isDir,
			Size:  size,
		})
	}
	slices.SortFunc(entries, func(a, b domain.DeviceFileEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return entries
}

func (dev *RedroidAdapter) PushFile(ctx context.Context, localPath, remotePath string) error {
	clean, err := SanitizeAndroidPath(remotePath)
	if err != nil {
		return err
	}
	if clean == androidStorageRoot {
		return errors.New("目标路径不能为根目录")
	}
	_, err = command(ctx, 120*time.Second, "", "adb", "-s", dev.cfg.ADBAddr, "push", localPath, clean)
	return err
}

func (dev *RedroidAdapter) PullFile(ctx context.Context, remotePath, localPath string) error {
	clean, err := SanitizeAndroidPath(remotePath)
	if err != nil {
		return err
	}
	if clean == androidStorageRoot {
		return errors.New("无法直接下载根目录")
	}
	_, err = command(ctx, 120*time.Second, "", "adb", "-s", dev.cfg.ADBAddr, "pull", clean, localPath)
	return err
}

// ---- SimAdapter: Simulated Volume & Virtual /sdcard File Transfer ----

func (dev *SimAdapter) ensureSimStateLocked() {
	if dev.volMax == 0 {
		dev.volMax = 15
		dev.volLevel = 8
	}
	if dev.simFiles == nil {
		dev.simFiles = map[string][]byte{
			"/sdcard/Download/README-Redroid.txt": []byte("maa-EZGUI 模拟安卓虚拟机文件传输区\n你可以在屏幕页上传或下载 /sdcard 下的任意文件。\n"),
			"/sdcard/Pictures/sample-note.txt":    []byte("模拟截图目录示例文件\n"),
		}
		dev.simDirs = map[string]bool{
			"/sdcard":           true,
			"/sdcard/Download":  true,
			"/sdcard/Pictures":  true,
			"/sdcard/Documents": true,
		}
	}
}

func (dev *SimAdapter) GetVolume(ctx context.Context) (domain.VolumeState, error) {
	if err := ctx.Err(); err != nil {
		return domain.VolumeState{}, err
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	dev.ensureSimStateLocked()
	return domain.VolumeState{Level: dev.volLevel, Max: dev.volMax, Muted: dev.volMuted || dev.volLevel == 0}, nil
}

func (dev *SimAdapter) AdjustVolume(ctx context.Context, action string, level *int) (domain.VolumeState, error) {
	if err := ctx.Err(); err != nil {
		return domain.VolumeState{}, err
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	dev.ensureSimStateLocked()
	if !dev.probe.BootCompleted {
		return domain.VolumeState{}, errors.New("安卓虚拟机未开机，请先启动虚拟机")
	}
	switch action {
	case "up":
		dev.volMuted = false
		dev.volLevel = min(dev.volMax, dev.volLevel+1)
	case "down":
		dev.volLevel = max(0, dev.volLevel-1)
		dev.volMuted = dev.volLevel == 0
	case "mute":
		if dev.volMuted || dev.volLevel == 0 {
			dev.volMuted = false
			if dev.volLevel == 0 {
				dev.volLevel = 8
			}
		} else {
			dev.volMuted = true
		}
	case "set":
		if level == nil {
			return domain.VolumeState{}, errors.New("请提供目标音量值")
		}
		dev.volLevel = max(0, min(dev.volMax, *level))
		dev.volMuted = dev.volLevel == 0
	default:
		return domain.VolumeState{}, fmt.Errorf("不支持的音量操作 %q", action)
	}
	effective := dev.volLevel
	if dev.volMuted {
		effective = 0
	}
	return domain.VolumeState{Level: effective, Max: dev.volMax, Muted: dev.volMuted || effective == 0}, nil
}

func (dev *SimAdapter) SendKeyEvent(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch key {
	case "home", "back":
	default:
		return fmt.Errorf("不支持的按键事件 %q", key)
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if !dev.probe.BootCompleted {
		return errors.New("安卓虚拟机未开机，请先启动虚拟机")
	}
	return nil
}

func (dev *SimAdapter) ListFiles(ctx context.Context, dir string) ([]domain.DeviceFileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	clean, err := SanitizeAndroidPath(dir)
	if err != nil {
		return nil, err
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	dev.ensureSimStateLocked()
	if !dev.probe.BootCompleted {
		return nil, errors.New("安卓虚拟机未开机，请先启动虚拟机")
	}
	if !dev.simDirs[clean] {
		return nil, fmt.Errorf("目录不存在：%s", clean)
	}

	out := []domain.DeviceFileEntry{}
	seen := map[string]bool{}
	for d := range dev.simDirs {
		if d != clean && path.Dir(d) == clean && !seen[d] {
			seen[d] = true
			out = append(out, domain.DeviceFileEntry{Name: path.Base(d), Path: d, IsDir: true})
		}
	}
	for f, data := range dev.simFiles {
		if path.Dir(f) == clean && !seen[f] {
			seen[f] = true
			out = append(out, domain.DeviceFileEntry{Name: path.Base(f), Path: f, IsDir: false, Size: int64(len(data))})
		}
	}
	slices.SortFunc(out, func(a, b domain.DeviceFileEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

func (dev *SimAdapter) PushFile(ctx context.Context, localPath, remotePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	clean, err := SanitizeAndroidPath(remotePath)
	if err != nil {
		return err
	}
	if clean == androidStorageRoot {
		return errors.New("目标路径不能为根目录")
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	dev.ensureSimStateLocked()
	if !dev.probe.BootCompleted {
		return errors.New("安卓虚拟机未开机，请先启动虚拟机")
	}
	dev.simDirs[path.Dir(clean)] = true
	dev.simFiles[clean] = data
	return nil
}

func (dev *SimAdapter) PullFile(ctx context.Context, remotePath, localPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	clean, err := SanitizeAndroidPath(remotePath)
	if err != nil {
		return err
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	dev.ensureSimStateLocked()
	if !dev.probe.BootCompleted {
		return errors.New("安卓虚拟机未开机，请先启动虚拟机")
	}
	data, ok := dev.simFiles[clean]
	if !ok {
		return fmt.Errorf("文件不存在：%s", clean)
	}
	return os.WriteFile(localPath, data, 0600)
}

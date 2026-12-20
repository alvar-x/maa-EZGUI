package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/doctor"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

const onboardingKey = "onboarding.state"

func (s *Server) handleOnboarding(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		var patch map[string]*bool
		if err != nil || json.Unmarshal(raw, &patch) != nil || patch == nil {
			writeError(w, 400, errors.New("引导状态必须为 JSON 对象"))
			return
		}
		for key, value := range patch {
			if value == nil || (key != "dismissed" && key != "arknightsInstalled" && key != "gameLoggedIn") {
				writeError(w, 400, errors.New("引导状态字段无效"))
				return
			}
		}
		data, _ := json.Marshal(patch)
		if err := s.cfg.Store.PatchSetting(ctx, onboardingKey, string(data)); err != nil {
			writeError(w, 500, errors.New("无法保存引导状态"))
			return
		}
	}
	status, err := s.onboardingStatus(ctx)
	if err != nil {
		writeError(w, 500, errors.New("无法读取引导状态"))
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) onboardingStatus(ctx context.Context) (domain.OnboardingStatus, error) {
	var result domain.OnboardingStatus
	var flags map[string]bool
	var installed update.Manifest
	for key, dst := range map[string]any{onboardingKey: &flags, "update.installed": &installed} {
		raw, err := s.cfg.Store.GetSetting(ctx, key)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return result, err
		}
		if err := json.Unmarshal([]byte(raw), dst); err != nil {
			return result, err
		}
	}
	succeeded, err := s.cfg.Store.HasSucceededRun(ctx)
	if err != nil {
		return result, err
	}
	checks := map[string]string{}
	if !s.cfg.SimMode {
		probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		cfg := s.cfg.Doctor
		cfg.Panel = true
		for _, c := range doctor.Run(probeCtx, cfg) {
			checks[c.ID] = c.Status
		}
	}
	return onboardingSteps(checks, s.cfg.SimMode, flags, installed.VersionCode > 0, succeeded), nil
}

func onboardingSteps(checks map[string]string, sim bool, flags map[string]bool, installed, succeeded bool) domain.OnboardingStatus {
	result := domain.OnboardingStatus{Dismissed: flags["dismissed"], CheckedAt: time.Now().UnixMilli()}
	ready := func(ids ...string) bool {
		for _, id := range ids {
			if !sim && checks[id] != "pass" {
				return false
			}
		}
		return true
	}
	add := func(id, title string, done bool, summary, status, problem, hint, action string) {
		step := domain.OnboardingStep{ID: id, Title: title, Status: "done", Summary: summary}
		if done {
			result.CompletedCount++
		} else {
			step.Status, step.Summary, step.Hint, step.ActionKind = status, problem, hint, action
		}
		result.Steps = append(result.Steps, step)
	}
	add("panel_service", "面板服务正常", true, "已连接面板", "", "", "", "")
	add("docker_env", "Docker 与 Compose 环境正常", ready("docker", "docker.compose", "docker.daemon"), "容器服务可访问",
		"blocked", "无法访问容器服务", "请管理员检查 Docker、Compose 插件和受限 helper 的安装与权限。", "")
	add("android_kernel", "Android 内核支持", ready("binder", "hwbinder", "vndbinder", "memfd"), "Binder 和 memfd 已就绪",
		"blocked", "未确认内核支持", "在宿主机检查 binderfs、三个 Binder 字符设备和 memfd，容器环境还需确认设备透传。", "")
	add("redroid_image", "Redroid 镜像就绪", ready("redroid.image"), "本机已有 Android 镜像",
		"blocked", "未检测到已配置的镜像", "请管理员在 /srv/stacks/redroid 下运行 sudo docker compose pull redroid 后重新检测。", "")
	maaReady := ready("maa.resources") && (ready("maa.bundle") || checks["maa.bundle"] != "fail" && ready("maa.cli"))
	add("maa_env", "MAA 环境就绪", maaReady, "CLI、Core 和资源已就绪",
		"action", "请准备 CLI、Core 和资源", "先安装 maa-cli v0.7.8 或更高版本，再到设置中检查并安装 MAA 更新。", "settings")
	add("arknights_apk", "明日方舟已安装", installed || flags["arknightsInstalled"] || succeeded, "已确认安装游戏",
		"action", "安装 B 服客户端后确认", "", "install")
	add("game_login", "已登录游戏", flags["gameLoggedIn"] || succeeded, "已确认登录",
		"action", "在投屏中登录并进入游戏首页", "", "login")
	add("first_test_run", "首次自动化测试通过", succeeded, "已有成功的任务记录",
		"action", "用「一键长草」运行一次任务", "", "test")
	result.TotalCount = len(result.Steps)
	result.AllCompleted = result.CompletedCount == result.TotalCount
	return result
}

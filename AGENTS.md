# maa-EZGUI 开发指南

面板通过 Go 协调 Redroid、MAA 任务和内置排程。Vue 3 SPA 嵌入同一个 Linux 二进制，状态保存在 SQLite 和独立的运行目录。

## 改动入口

- `cmd/` 解析子命令，`internal/app/` 组装依赖。查 HTTP、鉴权、投屏反代从 `internal/api/` 开始。
- `internal/coordinator/` 管理设备租约和任务仲裁。设备操作经 `internal/device/`，任务执行经 `internal/maa/`，更新校验在 `internal/update/`。保留模拟实现与真实实现的行为一致性。
- `web/src/` 放 Vue 页面和组件。复用已有样式，复选框默认使用 `<EzCheckbox />`。
- 接口变更同步 `contracts/openapi.yaml`、前端调用和测试。事件变更检查 `contracts/events.json`。任务参数改 `schemas/tasks/` 与对应编译器，Schema 只放声明式数据。
- `deploy/` 包含 Compose、systemd、诊断与发布入口。遇到启动、投屏、任务或更新问题先读 [排障手册](docs/TROUBLESHOOTING.md)，改设备适配前读 [兼容性记录](docs/COMPATIBILITY.md)。

## 运行与安全边界

- 保持 Redroid 13、ws-scrcpy 1.19-ws8、maa-cli >= 0.7.8。容器按需启停，保持 `restart: "no"`。面板服务自启并负责排程，应用生效序列后自动运行。
- 服务账号 `maa-ezgui` 禁止加入 `docker` 组。服务只能经 `/opt/maa-ezgui/helpers/docker` 白名单操作容器，不得绕过 helper、开放 Docker socket 或授予通用 sudo。
- ADB 和投屏上游固定在 `127.0.0.1:5555`、`127.0.0.1:8000`。用户经 `:8088` 面板认证进入投屏。保留 WebSocket 同源和鉴权检查。
- 提交前检查差异，禁止提交密钥、Cookie、内网地址、私人主机名、账号和现场日志。Issue 只附人工复核后的脱敏报告。

## 本地验证与发布

从仓库根目录操作。修改 Go 后用 `gofmt` 格式化并添加相应回归测试。

- `make test` 执行 vet 和竞态测试。`make verify-gate` 还校验 Schema 与本地验收用例。交付前确认相关检查通过，注明未验证的实机行为。
- `make build` 执行前端类型检查、打包并生成 `dist/maa-ezgui`。交叉构建传 `ARCH=amd64` 或 `ARCH=arm64`。
- `make doctor` 从源码执行体检。未构建时可用 `bash deploy/doctor.sh --standalone`。采集 Issue 用 `maa-ezgui doctor --format markdown`。
- 首次安装先运行 `bash deploy/bootstrap.sh --dry-run`。已自行准备依赖可用 `bash deploy/install.sh --dry-run`。改 Shell 后逐个执行 `bash -n`。
- 仅在明确授权后执行真实安装、启停服务或远程发布。运行中的面板升级用 `deploy/deploy.sh`，按 [部署说明](deploy/README.md) 先做离线演练并检查回退结果。

# 环境兼容性与真机适配记录（Compatibility & Field Fixes）

本文档记录 `maa-EZGUI` 在真实 Linux / Proxmox LXC / Redroid / `maa-cli` 环境中已验证的兼容性边界与现场踩坑修正，供后续开源发布与跨环境部署参考。

---

## 1. 已验证运行基线

| 组件 | 已验证版本 / 配置 | 说明 |
|---|---|---|
| 宿主机 / 容器 | Linux x86_64（Proxmox VE LXC，kernel 7.0.x） | 需开启 `binderfs` 与 DRI 渲染节点（`/dev/binderfs/{binder,hwbinder,vndbinder}`、`/dev/dri/renderD128`） |
| 容器运行时 | Docker Engine + Docker Compose v2 | 通过 `/opt/maa-ezgui/helpers/docker` 最小权限白名单受控调用，不将 `maa-ezgui` 加入 `docker` 组 |
| Android 镜像 | `erstt/redroid:13.0.0_ndk_ChromeOS`（Android 13） | 1280×720@240dpi，开启 `ro.secure=1`、host GPU 渲染 |
| 投屏上游 | `maa-ezgui-ws-scrcpy:1.19-ws8`（由 [deploy/Dockerfile.ws-scrcpy](../deploy/Dockerfile.ws-scrcpy) 基于 `NetrisTV/ws-scrcpy` 构建） | 由 `maa-EZGUI` 反向代理至 `/screen-proxy/`，不需单独对外暴露；原生支持 Android 13/14/15 |
| ADB | Android Debug Bridge 1.0.41（Debian 34.0.4） | 目标地址 `127.0.0.1:5555` |
| MAA CLI & Core | `maa-cli v0.7.8` + `MaaCore v6.23.4` + `MaaResource` | 全量 17 项任务 Schema 通过离线 `--dry-run` 验证 |
| APK 自动更新工具（可选） | `aapt`、`apksigner` | 仅在使用面板内 APK 自动更新校验时需要；缺失时不影响开关机、投屏、任务与排程 |

---

## 2. 真机联调发现的兼容性问题与修复记录

### 2.1 Redroid DNS 就绪检查遇 CDN CNAME 必然超时（已修复）
- **现象**：首次在真机点击开机时，Redroid 容器和 `sys.boot_completed=1` 均已正常启动且网络连通，但面板报错 `redroid DNS: context deadline exceeded` 并进入 `fault`（设备异常）状态。
- **根因**：`internal/device/redroid.go` 原逻辑使用 `strings.HasPrefix(output, "PING ak-conf.hypergryph.com")` 判断 DNS 就绪。在真实 Android 13（`iputils` `ping`）中，`ak-conf.hypergryph.com` 解析后指向阿里云高防 CNAME，脱敏后的首行示例如下。
  ```text
  PING cdn.example.org (203.0.113.10) 56(84) bytes of data.
  ```
  尽管 `ping` 返回 `exit 0`（延迟 ~25 ms），精确域名字符串前缀比对仍恒为 `false`，导致循环等待 45 秒后超时。
- **修复**：改为 `pingDNSReady(output, err)`，在以下任一条件满足时判定 DNS 就绪：
  1. `ping` 退出码为 `0`；或
  2. 输出首行以 `PING ` 开头且包含解析出的目标地址括号 `(<ip>)`（同时兼容 CNAME、IPv4/IPv6 以及丢弃 ICMP 回包但 DNS 正常解析的受限网络），同时仍拒绝 `unknown host` / `bad address` 等真实 DNS 失败。
- **兼容性启示（开源注意）**：不同发行版 / Android 版本的 `ping`（iputils vs BusyBox / toybox）对 CNAME 的首行展示并不一致，不能假定输出中会原样保留请求域名。

### 2.2 设备生命周期故障未写入「故障信息」面板（已修复）
- **现象**：`OpenVM` / `OpenScreen` / `ShutdownVM` / 空闲自动关机失败时，仅在前端弹出短暂 Toast 并切换状态为 `fault`，故障页（`/incidents`）无对应记录，事后难以回溯原因。
- **修复**：在 `internal/coordinator/leases.go` 中新增 `recordDeviceIncident`，当设备开机（`device_boot`）、投屏/开游戏（`device_screen`）或关机（`device_shutdown`）发生非主动取消类错误时，自动异步写入 `incident` 表并尽力采集 `logcat` / 截图证据（单步 5s 超时，不阻塞状态机），实时推送至故障信息页与 Webhook。

### 2.3 `ws-scrcpy` 冷启动 `adb connect` 与 HTTP 端口监听竞态（已修复）
- **现象**：`docker compose --profile web up -d ws-scrcpy` 刚返回时，容器内 `adb` 服务或 Express HTTP 8000 端口可能尚未监听就绪；若 `StartScreenServer` 提前返回，浏览器 `iframe` 会瞬间收到反向代理的 `502 screen_upstream_unavailable` JSON。
- **修复**：在 `RedroidAdapter.StartScreenServer` 中同时等待两道就绪检查（总超时 15 秒）：① 循环重试 `docker exec ws-scrcpy adb connect redroid:5555`；② 轮询 `ScreenUpstream`（`http://127.0.0.1:8000`）直到返回 HTTP `< 500` 后再放行前端加载 `iframe`。

### 2.4 `maa-cli v0.7.8` 离线镜像与隔离服务用户目录（已修复）
- **现象 1**：非托管（`system`）模式下，若 `[hot_update]` 写入指向空本地回环镜像的 `api_url`，`maa-cli v0.7.8` 会并行请求 7 个热更 JSON 并因 404 直接中止。
  - **修复**：`internal/maa/mirror.go` 引入 `FrozenMirror.HasFiles`；无缓存文件时不写 `api_url`，并显式写入 `[resource]\nauto_update = false` 与 `[hot_update]\nauto_update = false`。
- **现象 2**：`maa-ezgui.service` 以独立用户 `maa-ezgui` 运行并启用 `ProtectHome=yes`，无法访问 `/root/.local/share/maa`；且 `maa-cli` 要求进程工作目录（`cwd`）可写，否则 Rust/C++ 运行时写入日志异常中止。
  - **部署要求**：初始化时将已有 `MaaCore` 与 `MaaResource` 同步至 `/var/lib/maa-ezgui/.local/share/maa`（属主 `maa-ezgui:maa-ezgui`）；每次调用 `maa-cli` 均将 `cmd.Dir` 设为该次 attempt 的独立可写目录。

### 2.5 `ws-scrcpy` 子路径反代 WebSocket 空白与直连画面（已修复）
- **现象**：`ws-scrcpy` 容器运行正常且已连接 `redroid:5555`，但通过面板内嵌 `/screen-proxy/` 打开投屏时页面空白。
- **根因**：`scavin/ws-scrcpy` 的前端 `bundle.js` 在拼接默认 WebSocket 地址时忽略当前 `location.pathname`，硬编码向站点根路径 `ws://<host>/?action=multiplex` 发起升级请求，导致请求落入前端 SPA 静态兜底路由而非 `/screen-proxy/` 反向代理。
- **修复**：
  1. 后端 `internal/api/server.go` 在根路径 `/` 识别 `Upgrade: websocket` 请求并通过 `requireAuth(screenProxy)` 认证后转发至本地 `ws-scrcpy`（保持同源检查与凭证剥离）。
  2. 前端 `web/src/pages/ScreenView.vue` 将真机 `iframe` 默认直连至 `/screen-proxy/#!action=stream&udid=redroid%3A5555&player=mse&ws=...`（指向 `/screen-proxy/?action=proxy-adb&remote=tcp%3A8886&udid=redroid%3A5555`），使用纯 HTTP/HTTPS 均兼容的 `mse`（H264 Converter）播放器，点击「启动屏幕」后直接进入实时画面而无需二次选择设备。

### 2.6 旧版 `scavin/ws-scrcpy:latest` 在 Android 13 崩溃灰屏（已修复）
- **现象**：投屏已连上且右侧控制栏显示正常，但画面区域一直灰屏无视频流。
- **根因**：社区镜像 `scavin/ws-scrcpy:latest` 停更于 2022 年 6 月，内置的 `scrcpy-server.jar`（`1.19-ws2`）早于 Android 13 发布。Android 13 变更了系统隐藏方法签名 `IDisplayManager.getDisplayIds()`，导致容器推送的 `scrcpy-server` 在每次 WebSocket 连接时于设备侧抛出：
  ```text
  java.lang.NoSuchMethodException: android.hardware.display.IDisplayManager$Stub$Proxy.getDisplayIds []
  ```
  从而无法下发任何 H.264 视频帧。
- **修复**：提供可复现的 [deploy/Dockerfile.ws-scrcpy](../deploy/Dockerfile.ws-scrcpy)，固定从官方上游 `NetrisTV/ws-scrcpy`（`1.19-ws8`，含 Android 13/14/15 适配与 MediaCodec 错误恢复）多阶段构建约 ~250 MB 的精简镜像 `maa-ezgui-ws-scrcpy:1.19-ws8`，并在 `/srv/stacks/redroid/docker-compose.yml` 中替换 `ws-scrcpy` 镜像。

### 2.7 Redroid 13 下 MaaCore 默认 `minitouch` 触发 `TouchModeNotAvailable` / `SIGSEGV`（已修复）
- **现象**：运行 MAA 任务时日志输出 `Connected` 后紧接着报 `TouchModeNotAvailable`，随后 `StartUpTask` 触发 `SIGSEGV` 异常退出。
- **根因**：`CLIExecutor` 为每次 attempt 生成隔离的 `$MAA_CONFIG_DIR` 时仅写入了 `cli.toml` 而未生成 `profiles/default.toml`，`maa-cli` 默认启用 `minitouch` 触控模式。Redroid 13 无头容器不支持 `minitouch`，导致 `MinitouchController` 连接失败后后续任务访问空控制器崩溃。
- **修复**：`internal/maa/cli.go` 自动在 `$MAA_CONFIG_DIR/profiles/default.toml` 中生成 Redroid 兼容配置（`preset = "ADB"`、`touch_mode = "ADB"`、`cpu_ocr = true`、`adb_lite_enabled = false`、`kill_adb_on_exit = false`）。

### 2.8 PVE 非特权 LXC 内 Redroid 13 启动约 23ms 退出（退出码 129，已改为特权 LXC 单一路径）
- **实测环境**：Proxmox VE 9.3.1（内核 `7.0.14-30-pve`）、非特权 Debian 12 LXC、容器内 Docker `privileged`、软件渲染、`erstt/redroid:13.0.0_ndk_ChromeOS`。
- **现象**：容器启动约 23ms 后立即退出，退出码 `129`（`SIGHUP`），非 OOM，`docker logs redroid` 为空。将 Binder 节点临时改为 `0666` 无效。
- **定位证据**：`strace` 跟踪 containerd 子进程确认，Android 13 `/init` 读取 `/proc/sys/kernel/kptr_restrict` 成功，但以写模式打开该路径返回 `EACCES`，随后立即输出 abort 信息与回溯并被 `SIGHUP` 终止（对应 AOSP `system/core/init/security.cpp` 中 `SetKptrRestrictAction` 写入失败时调用 `LOG(FATAL)`）。
- **结论与现状**：
  - 退出码 `129` 仅表示收到 `SIGHUP`（含 `init` 异常中止等多种可能），排查时不可仅凭退出码 `129` 直接定因，需结合容器日志、内核/LXC 类型与设备状态判断。
  - `v0.1.5` 起 `deploy/pve-setup.sh` 统一以特权 Debian 12 LXC（搭配独立私有 BinderFS 与 `maa-ezgui-binder-<ID>.service` 动态设备号服务）作为唯一官方 PVE 自动创建路径，已在 PVE 9.3.1 上完成冷启动、宿主机重启、投屏、APK 安装与回滚实测。强隔离场景建议改用独立 VM 运行 Linux 安装脚本。

### 2.9 无头 Intel 核显（Alder Lake `i915` + `VT-d`）开启 `gpu_mode=host` 可能导致宿主机硬死机
- **实测环境**：Proxmox VE 9.3.1（内核 `7.0.14-30-pve`）、Intel Alder Lake UHD 730（无显示器连接，`i915` 日志显示 `VT-d active for gfx access` 与 `Cannot find any crtc or sizes`）、LXC 透传 `/dev/dri` 且 Redroid 配置 `androidboot.redroid_gpu_mode=host`。
- **现象**：Redroid 持续运行 MAA 任务 10–15 分钟后，宿主机偶发整机硬死机（无 `journalctl` 报错、无 `pstore` 转储，仅硬重启恢复）。
- **处理与回退**：
  - 默认 `deploy/pve-setup.sh --create` **不透传 GPU**，`deploy/install.sh` 检测到容器内无 `/dev/dri` 时会自动写入 `REDROID_GPU_MODE=guest`，标准安装路径不受此问题影响。
  - 若在裸机 Linux 或手动传 `--gpu` 的无头 Intel 宿主机上遇到类似硬死机，请将 `/srv/stacks/redroid/.env` 中的 `REDROID_GPU_MODE`（或 `docker-compose.yml` 中的 `androidboot.redroid_gpu_mode`）改为 `guest`，移除 `/dev/dri` 挂载并重建 `redroid` 容器即可稳定运行。

---

## 3. 开源部署兼容性自检清单

在新机器（宿主机 / VM / Proxmox LXC）部署前，建议确认：
1. **内核设备权限与动态主设备号**：`/dev/binderfs/{binder,hwbinder,vndbinder}` 与 `/dev/dri/renderD128` 需对容器可用。**Linux 内核每次重启宿主机都会动态分配 `binderfs` 主设备号（如 `511` / `237`），禁止在 `/etc/pve/lxc/<ID>.conf` 手工写死 `c 511:* rwm` 等静态设备号**；请使用 `deploy/pve-setup.sh` 自动生成的开机 `maa-ezgui-binder-<ID>.service` 在每次启动 CT 前动态生成当次真实设备号规则。
2. **端口暴露策略**：
   - `8088`：`maa-EZGUI` 面板端口（自带登录认证与限流）。
   - `5555`（Redroid ADB）与 `8000`（`ws-scrcpy`）：推荐在正式切流后于 `docker-compose.yml` 中绑定至 `127.0.0.1:5555:5555` 与 `127.0.0.1:8000:8000`，仅经由面板认证访问。
3. **非 `x86_64` 架构**：`Makefile` 支持 `make build ARCH=arm64`，同时需确保目标机安装了对应架构的 `maa-cli`、`MaaCore` 与 Redroid 镜像。
4. **公网/代理网络环境**：如宿主机处于非中国大陆或自定义代理环境，请在「设置」中配置 PRTS/更新代理，并确认容器内 DNS 可正常解析 `ak-conf.hypergryph.com`。

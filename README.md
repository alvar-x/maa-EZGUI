<img src="assets/icon.svg" width="64" height="64" alt="maa-EZGUI">

# maa-EZGUI

面向个人 HomeLab 与多端扩展演进的《明日方舟》MAA 轻量 Web 控制面。

`maa-EZGUI` 以 **执行面自治、配置数据化、能力而非平台导向、默认保守安全** 为设计准则，将底层 Redroid Android 容器、`maa-cli` 执行引擎、`ws-scrcpy` 投屏与面板内置排程统一收拢为一个高密度、移动端友好的现代控制面板，同时为未来的 **Android 真机远控、Windows 远程 Agent、PRTS 数据底座与轻量 AI 自动维护功能块** 预留清晰边界。

---

## 快速安装与卸载

> **内核兼容性**　新装系统建议优先选用 Linux 6.1 或更新的长期支持内核。Redroid 需要可用的 `binder`、`hwbinder`、`vndbinder` 三个设备和 `memfd`。PVE 自动安装脚本需要**宿主机**支持 BinderFS；遇到设备缺失或权限错误请看 [Binder 排障说明](docs/TROUBLESHOOTING.md#1-开机失败缺少-binder)。
>
> **网络说明**　若主机无法直连 GitHub，可在当前终端先执行 `export https_proxy=http://<代理IP>:<端口> http_proxy=http://<代理IP>:<端口>` 再运行下方命令。

### 方案一：PVE 宿主机新建 LXC（推荐 HomeLab）

**第 1 步 · 在 PVE 宿主机（root）创建独立 LXC 并配置 BinderFS**

默认新建 **Debian 12 特权 CT**（4 核 / 6 GiB / 40 GiB / `vmbr0`，自动配置独立 BinderFS、放开容器能力与 AppArmor 以运行 Redroid，写入前会弹出确认）。特权 LXC 与宿主机共享内核，若需要强隔离请改用独立 VM 并按下方「方案二」安装。

```bash
curl -fsSLO https://github.com/alvar-x/maa-EZGUI/releases/latest/download/pve-setup.sh
bash pve-setup.sh --create
```

> 可按需追加参数覆盖默认值：`--ctid 108`、`--hostname maa-ezgui`、`--cores 4`、`--memory 6144`、`--disk 40`、`--storage local-lvm`、`--bridge vmbr0`、`--gpu renderD128`；若已有已关机的 Debian/Ubuntu CT，可改用 `bash pve-setup.sh --ctid <ID>`。详见[安装与发布说明](deploy/README.md#pve-lxc)。

**第 2 步 · 在 PVE 控制台为新建的 LXC 安装面板**

`pve-setup.sh` 完成后会自动启动 CT 并在末尾打印完整安装命令，直接复制执行即可：

```bash
pct exec <CTID> -- bash <pve-setup打印的路径> --repo alvar-x/maa-EZGUI --release <版本>
```

---

### 方案二：Debian / Ubuntu 裸机、虚拟机或已配置 Binder 的 LXC

在具备 `systemd`、Android Binder 内核支持和 `memfd` 的系统上执行（`amd64` 为验证基线，`arm64` 为实验支持）：

```bash
curl -fsSLO https://github.com/alvar-x/maa-EZGUI/releases/latest/download/bootstrap.sh
sudo bash bootstrap.sh
```

---

### 第 3 步 · 首次打开面板完成引导

1. 在可信网络（局域网或 Tailscale）中打开 `http://<主机IP>:8088`，设置管理员密码。
2. 跟随总览页的**首次使用引导**完成环境检查、游戏安装（支持 B 服官方源一键安装或本地上传 APK）与登录，并试跑一次任务。
3. 在「任务与排程」中应用生效序列后，面板会在后台按时自动运行，关闭浏览器也不受影响。
4. 如遇启动、投屏或网络异常，可执行 `maa-ezgui doctor` 体检，详见[安装与发布说明](deploy/README.md)和[排障手册](docs/TROUBLESHOOTING.md)。

---

### 卸载与回滚

**PVE 宿主机（需先停止目标 CT，并与 `pve-setup.sh` 放在同一目录执行）**

```bash
curl -fsSLO https://github.com/alvar-x/maa-EZGUI/releases/latest/download/pve-rollback.sh

# 方式 A：仅撤销宿主机 BinderFS / systemd / LXC 适配（保留 CT 与磁盘数据）
pct stop <CTID>
bash pve-rollback.sh --ctid <CTID>

# 方式 B：彻底卸载并销毁整台 CT（仅允许销毁本脚本创建的 CT，会要求再次输入 CTID 确认）
pct stop <CTID>
bash pve-rollback.sh --ctid <CTID> --purge-ct
```

**Linux 裸机、虚拟机或 LXC 容器内**

```bash
curl -fsSLO https://github.com/alvar-x/maa-EZGUI/releases/latest/download/bootstrap-rollback.sh

# 停用并卸载面板服务、helper、sudoers 与 Compose 配置（默认保留数据库与游戏数据）
sudo bash bootstrap-rollback.sh
```

## 核心特性（v0.1）

- **零黑话日常体验**：底层维护锁与并发仲裁完全隐藏在后台协调器中。总览页直接提供 **打开游戏 / 打开屏幕 / 快速运行** 以及类 MAA 桌面版的「一键长草」临时勾选项，退出屏幕后无人使用自动进入 **5 分钟宽限倒计时**并安全停机释放内存。
- **OOP 组合式任务与排程**：以「功能步骤（Step）→ 单次任务（SingleTask）→ 日任务（DailyPlan）→ 周任务（WeeklyPlan，支持混编日任务与单次任务）+ 额外任务（ExtraTask）」组织任务；首页临时勾选仅作本次运行，不污染定时模板；手操游戏时定时任务静默排队，绝不抢控。
- **扩展** 提供作业站导入、基建排班、仓库与干员识别、公招助手及活动小游戏。参阅[操作与调试说明](docs/EXTENSIONS.md)。
- **运行期协同介入与实时步骤**：支持 MAA 运行期间直接开屏查看与协同操作，顶部状态条实时展示当前执行步骤（如 `正在运行：基建换班 (3/8)`），并提供「终止任务并接管」与「退出屏幕」控制。
- **三层黑匣子故障中心**：失败时自动在容器停机前抢救 MAA 日志 + Android/Redroid `logcat` + 失败瞬间截图，关联单次运行快照，关键英文错误旁附中文提示。打开故障详情可下载脱敏诊断包，分享前请人工复核。
- **异常通知**：在设置页选填 Webhook（含 Bark、飞书）、Telegram 或邮件，接收失败、排程跳过和低磁盘提醒。详见[通知配置与诊断包](docs/TROUBLESHOOTING.md#异常通知与诊断包)。
- **三轨更新与离线安装**：
  - **面板自更新**：左下角菜单支持一键检查/开启自动更新（SHA-256 校验、受限 helper 原子切换、健康检查失败自动回退，完成后页面自动刷新）。
  - **MAA（CLI / Core / 资源）**：接入面板统一管理，支持独立自动更新开关、发现后延迟 1 小时自动安装（不弹窗）、立即更新与保留上一版的手动回滚；关闭自动更新时同步冻结 `maa-cli` 内置更新。
  - **B 服游戏 APK**：流式下载 + 原生验签/`versionCode`/`arm64-v8a` 校验，支持官方源免指纹首次手动安装、已有安装自动覆盖更新（`adb install -r` 保留数据）、4 GiB 离线本地流式上传及启动失败 24h 已验签缓存复用。
- **开箱安装、重启自愈与成对回滚**：单 Go 二进制内嵌 Vue 3 SPA + 纯 Go SQLite，配套 `pve-setup.sh` / `pve-rollback.sh` 与 `bootstrap.sh` / `bootstrap-rollback.sh`；PVE 宿主机重启自动动态刷新 BinderFS 主设备号（不写死静态设备号）；默认收窄宿主机 ADB (`5555`) 与 `ws-scrcpy` (`8000`) 至 `127.0.0.1`。

---

## 技术栈

- **后端控制面**：Go（单二进制多子命令 `serve / enqueue / drain / reconcile`，内嵌 `embed.FS`）
- **数据存储**：SQLite（`modernc.org/sqlite`，无 CGO，WAL 模式）+ 原生文件（原始 TOML、运行日志与黑匣子证据）
- **前端界面**：Vue 3 + TypeScript + Vite + Tailwind CSS（类 Zashboard 高密度卡片风格，深浅色切换 + PWA，通过独立 `contracts/` 与 Design Tokens 保证未来可无痛换肤或迁移）
- **运行与部署**：支持 Linux 单文件部署，升级时通过版本目录和原子切换保留回退路径

---

## 开源生态与后续扩展规划

### 1. MAA 开源社区生态

`maa-EZGUI` 构建于活跃的 MAA 开源生态之上，开发与后续能力扩展应持续参考官方项目与协议：

- **MaaAssistantArknights（MAA）**：核心自动化任务与资源定义（<https://maa.plus/>）
- **maa-cli**：Linux 无头命令行前端与任务配置体系（<https://github.com/MaaAssistantArknights/maa-cli>）
- **MaaCore 集成协议**：未来若需更细粒度的实时回调、暂停/续跑或直接进程内驱动，可通过 `Executor` 抽象平滑演进（<https://docs.maa.plus/zh-cn/protocol/>）
- **MaaFramework**：通用图像识别与 Pipeline 框架参考（<https://github.com/MaaXYZ/MaaFramework>）

更多 Linux 接入说明与无头验证要点详见 [MAA.md](MAA.md)。

### 2. PRTS Wiki 数据底座规划

未来规划接入 **PRTS Wiki**（<https://prts.wiki/>）作为动态数据目录（`Data Catalog`）来源，按日/按活动周期同步静态游戏数据，无需人工或 AI 频繁修改核心代码即可增强面板体验：

- **今日开放关卡与活动倒计时**：在总览页「作战日报 / 今日关卡小提示」区域自动展示当日开放的资源本、剿灭提醒与活动剩余天数；
- **关卡与干员参数智能补全**：为「理智作战」「基建换班」「干员养成」等声明式表单提供最新的关卡代号、活动图与干员名称下拉选择；
- **掉落与刷图建议参考**：结合战报记录，为理智规划与周任务编排提供数据支撑。

### 3. AI 驱动的功能块自维护与多端远控演进

- **声明式 Task Schema**：任务参数与表单布局由 `schemas/tasks/*.json` 纯数据声明。MAA 上游更新时，可在开发环境或 CI由轻量 AI 代理自动生成 Schema 差异并执行分级闸门测试（低风险变更全绿后自动合入，高风险或涉及核心代码变更需人工确认）。
- **多端远控扩展**：后端按 `Node（控制主机） / Target（被控设备） / Runtime（执行器）` 与 `Capabilities` 能力声明分层，后续无需重写控制面即可接入 **Android 真机（授权 ADB）** 与 **Windows 远程执行 Agent（Go 单文件 `.exe`）**。

---

## 项目文档

- [需求规格说明书（SRS）](docs/SRS.md)
- [系统架构、核心算法与工程实现设计](docs/ARCHITECTURE.md)
- [MAA 项目关系与 Linux 接入备忘](MAA.md)

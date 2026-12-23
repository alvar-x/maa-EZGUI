# 本地构建与发布

使用 Go 1.27.5、pnpm、Python 3、Perl、curl 与 GNU coreutils。在仓库根目录运行 `make verify-gate` 执行静态检查、竞态测试、九项本地门禁及 Schema 校验。执行 `make build ARCH=amd64` 生成 Linux 单文件、SHA-256 与发布清单。构建包含前端类型检查和打包。

## PVE LXC

**特权 LXC 待受控实机验收。** 新建仅使用特权 Debian 12 LXC，与宿主机共享内核，容器被攻破可能危及宿主机。需要强隔离时请在独立 VM 运行 `bootstrap.sh`。目标是从联网的 PVE x86_64 主机开始，执行两个安装脚本后进入浏览器。需要 root、本机 cgroup v2、支持 BinderFS 的内核、可用的模板及 CT 存储。新建模式默认使用 `vmbr0` 和 DHCP，请先确认网络可信。只在独立测试环境试用。

1. 从同一可信 Release 获取 `pve-setup.sh`，先用 `bash pve-setup.sh --dry-run` 查看计划。正式执行 `bash pve-setup.sh`，直接回车新建特权 Debian 12 CT，或输入已关机的 Debian / Ubuntu CT 编号。独立脚本会校验同一发布源的 `binder.py` 与 `bootstrap.sh`。自行发布时指定 `--repo OWNER/REPO --release TAG`。
2. 在 PVE 终端复制输出的 `pct exec … -- bash …` 命令。它会在目标 CT 中运行面板安装器，按提示确认。完成后在可信局域网访问 CT 地址的 8088 端口，设置管理员密码，按首次引导安装游戏、登录并测试。Redroid 由面板按需启动。

新建时可指定编号和主机名，例如 `--create --ctid 221 --hostname maa-test`。回车采用自动编号和 `maa-ezgui-<CTID>`。若先前创建失败留下同编号的 LXC 目录，请选择其他空闲编号，脚本不会删除或放宽旧目录权限。只传 `--ctid` 表示适配已有容器。

新建默认 4 核、6144 MiB、40 GiB，随宿主机启动。脚本逐项询问未指定的资源，回车、输入 `y` 或 `yes` 保留默认，也可直接填正整数（内存用 MiB，磁盘用 GiB）。最后核对汇总，输入 `y` 或 `yes` 才执行，直接回车取消。`--dry-run` 仅显示计划；`--yes` 跳过询问并确认执行。用 `--create --ctid 221 --storage local-lvm --templates local --bridge vmbr0 --cores 4 --memory 6144 --disk 40` 指定参数。默认软件渲染，支持 PVE 设备映射的版本可加 `--gpu renderD128`。已有 CT 用 `--ctid 221`，保留原特权类型、网络、存储和自启策略。脚本启用 nesting，非特权 CT 还启用 keyctl，两者会扩大容器可用的内核接口。自定义 UID 映射、冲突的设备配置、待应用变更等需单独核对。不转换已有 CT 的特权类型。保留默认 AppArmor 和能力限制，不改宿主机 sysctl。

**本地版本验收**　将完整 amd64 发行包解压至可信目录，在包根目录运行 `bash deploy/pve-setup.sh --local --create`。它会将包内二进制和安装文件放入 CT，不会改用线上面板版本。模板、系统软件、镜像和 MAA 资源仍需网络。验收时先测无 GPU 的新 CT，再测其他环境。若必须手动补装依赖或修改配置才完成首次收菜，则验收未通过。还需验证 CT 和宿主机各自重启、两台 CT 设备隔离、排程去重和回退。

**恢复与回退**　每台 CT 的私有 BinderFS 挂载在宿主机 `/dev/maa-ezgui-binder-<ID>`。对应的 `pve-container@<ID>.service` 在启动前调用一次准备服务，重新计算三个字符设备的授权并绑定到 CT 内的 `/dev/{binder,hwbinder,vndbinder}`。仅本机生效，迁移、克隆或复用编号前应先撤销适配。重试时用原编号加 `--ctid`，不要再次新建。每个 CT 独立使用权限为 `0600` 的 Binder 设备。

先关闭目标 CT，将同版 `pve-rollback.sh` 和 `pve-setup.sh` 放在同一可信目录，在 PVE 宿主机运行。

```bash
bash pve-rollback.sh --ctid 221 --dry-run
bash pve-rollback.sh --ctid 221
```

默认只撤销适配，归档记录，保留 CT 和磁盘。旧版非特权 CT 仍可用 `bash pve-setup.sh --rollback --ctid 221`。若要**永久销毁 CT 和磁盘**，在首次回退时加 `--purge-ct`。仅限创建记录、CT 描述中的随机标记和配置指纹均匹配的新建 CT，`--yes` 也须再次输入 CTID。销毁成功后仅清理已确认无挂载的原目录内的 `rules.seccomp` 和空 `passthrough/`，保留未知文件、共享挂载、模板和备份。记录缺失或冲突时保留现场，请核对宿主机 `/var/lib/maa-ezgui-pve/<ID>/`，其中可能包含敏感信息，不要贴到 Issue。

## GitHub Release 首次安装

适用于运行 systemd 的 Debian / Ubuntu 主机。需要 Android Binder 设备和 memfd，容器环境先在宿主机配置透传。amd64 是验证基线，arm64 为实验支持。请在可信的空目录执行第一行，检查脚本来源并运行 `bash bootstrap.sh --dry-run`，确认预检结果后执行第二行。

```bash
curl -fsSLO https://github.com/alvar-x/maa-EZGUI/releases/latest/download/bootstrap.sh
sudo bash bootstrap.sh
```

- 交互安装时，下载版本可直接输入标签，回车或 `yes` 使用 latest。随后逐项选择补齐 APT 依赖、构建投屏镜像、准备 MAA、预拉取 Redroid。回车或 `yes` 保留默认，`no` 跳过该项（需自行提供相应依赖）。已指定的版本、已有完整本地包的版本和显式跳过的项目不再询问。汇总和后续系统操作的 `[y/N]` 提示须明确确认，回车取消。`--dry-run` 只读预检，`--yes` 自动确认。默认按需启动 Redroid。LXC 资源配额在宿主机配置。
- APT 先安装必需包，失败会中止。可选包单独尝试，缺少 `aapt` 或 `apksigner` 影响 APK 本地验签和更新，可稍后执行 `sudo apt-get install -y aapt apksigner`。
- 默认从 `alvar-x/maa-EZGUI` 的最新 Release 获取对应架构的归档和 `SHA256SUMS`。可用 `--repo owner/repo` 或 `MAA_EZGUI_REPO` 选择可信仓库，用 `--release v1.0.0` 固定版本。校验失败或归档含链接、越界路径时停止安装。校验清单和归档来自同一发布者，请确认发布者可信。
- 两个安装脚本用 curl 下载时，单个文件含重试最长 4 小时，终端显示进度、速度和预计剩余时间。断线或连续 10 分钟低于 1 KiB/s 时会尝试断点续传，脚本退出后清理临时文件。MaaCore 和资源安装合计最长 4 小时，连续 10 分钟无输出且数据和缓存文件无变化时中止。
- 在源码或已解压的发布目录中运行 `deploy/bootstrap.sh` 会优先使用 `--binary`、本地构建或随包二进制。独立脚本即使指定本地二进制，也需要下载配套安装文件。`--version` 只指定本地安装目录的版本名。
- 没有 `/dev/dri` 时，新装或与模板完全相同的栈自动设置 `REDROID_GPU_MODE=guest` 并移除 DRI 挂载。arm64 参考栈使用原生 Redroid 13 镜像并移除 x86 ABI 覆盖。自定义 Compose 保留原样，请按[排障手册](../docs/TROUBLESHOOTING.md)核对挂载和镜像。
- 裸机或虚拟机缺少 Binder 设备时，安装器尝试加载驱动、挂载 binderfs 和分配节点，通过 `maa-ezgui-binder.service` 在开机时恢复。容器内只验证透传。内核本身不支持时安装会停止。软件源没有 Compose v2 时，安装器提示下载 Docker Compose v2.40.3 并验证固定的 SHA-256。
- 若缺少 `/usr/local/bin/maa`，安装器会提示下载固定的 maa-cli v0.7.8，核对官方发布的 SHA-256，并以服务账号安装稳定版 Core 和资源。自行维护时传 `--skip-maa-cli`。CLI、Core 或资源安装失败时会返回非零。使用同一版本重跑可补齐缺少的资源，已托管的 MAA 版本由面板维护。
- 打开 `http://localhost:8088` 设置管理员密码，按「总览」的首次引导完成投屏登录与单次任务验证。隐藏后可在「设置 → 节点能力诊断」重新打开。在「任务与排程」应用生效序列后，面板自动按时运行。
- 引导通过受限 helper 的只读 `ps` 和 `check-redroid-image` 操作检查 Docker 与配置的镜像。旧版主机只更换面板二进制时，管理员还需核对并更新随包的 helper，保持 root 所有、权限 0755。旧主机启用面板自更新前，还需安装新版 `/opt/maa-ezgui/helpers/panel-update`、配套 sudoers 规则和 `maa-ezgui.service`。可在维护窗口从新版发行包重跑 `sudo bash deploy/install.sh`（不传新二进制），重启面板使服务配置生效。

### 撤销 Linux 或 CT 内的标准安装

先让面板空闲并关闭游戏设备，再从可信发行包运行 `sudo bash deploy/bootstrap-rollback.sh --dry-run`。核对后去掉 `--dry-run` 执行，`--yes` 跳过确认。面板版本回退仍用 `deploy/deploy.sh rollback`。

安装器在 root 专用的 `/opt/maa-ezgui/install-state/` 记录原文件、权限、服务状态和安装结果。撤销时停用受管服务，恢复或移除面板和 Binder 服务、helper、sudoers、命令链接及参考栈文件，恢复原服务状态。没有记录、校验不符或受管文件有后续改动时保留现场，需人工核对。保留数据库和运行目录 `/var/lib/maa-ezgui`、游戏数据 `/srv/stacks/redroid/data`、用户配置、账号、发布版本、Docker、镜像和系统依赖。

### 生成发布包

推送 `v*` 标签或手动运行 Release 工作流。手动运行时可指定标签，留空且选择分支时会生成手动预发布版本。流水线先执行门禁，再构建一次前端，生成双架构归档、独立脚本及校验清单。本地可在仓库根目录复现打包步骤。

```bash
pnpm --dir web install --frozen-lockfile
make web
make release-archive
```

## 离线演练

设置 `LOCAL_STAGING_DIR` 后，脚本只操作临时目录，不调用 SSH、systemd、ADB 或 Docker。以下命令在第二次发布时模拟探针失败，第二条发布命令应返回非零，current 应仍指向 first。

```bash
export LOCAL_STAGING_DIR="$(mktemp -d)"
VERSION=first bash deploy/deploy.sh
VERSION=second SIMULATE_HEALTH_FAILURE=1 bash deploy/deploy.sh
readlink "$LOCAL_STAGING_DIR/current"
```

可通过 `BINARY` 指定本地测试二进制。门禁使用独立临时目录与模拟的设备、CLI、签名工具和更新源。实机冻结、驱动与签名信任链仍需在授权接管时单独验收。

## 运行环境与权限

- 使用独立的 maa-ezgui 系统用户与同名组，状态目录为 /var/lib/maa-ezgui，程序与 releases 目录由 root 管理。不要把服务用户加入 docker 组。
- 将 maa-ezgui-docker-helper.sh 以 root 所有、0755 安装为 /opt/maa-ezgui/helpers/docker。该文件同时作为 PATH 包装器和 sudo 入口。通过 visudo 校验 sudoers.d-maa-ezgui，安装到 /etc/sudoers.d/maa-ezgui，权限 0440。保持 Compose 目录 /srv/stacks/redroid、配置、环境文件及父目录由 root 控制，服务用户仅可读取。仅支持固定 redroid 与 ws-scrcpy 操作。
- 只安装 `maa-ezgui.service`，由 systemd 管理自启和故障恢复。ADB 与投屏上游限制在回环地址。
- /etc/maa-ezgui/environment 可设置服务环境。安装 adb、aapt 与 apksigner。默认 B 服源首次安装需手动点击「立即更新 APK」，未指定指纹时依赖官方 HTTPS 渠道确认来源。MAA_EZGUI_APK_CERT_SHA256 在官方源可选，自定义清单必填。配置后严格比对已独立核验的签名证书。不要从候选 APK 获取信任指纹。
- MAA_EZGUI_MAA_MANIFEST 与 MAA_EZGUI_APK_MANIFEST 分别指向管理员信任的稳定版 HTTPS JSON 清单。字段为 version、url、sha256（64 位十六进制）、size（字节），APK 还需整数 versionCode。未配置自定义清单时使用内置官方来源。MAA 压缩包与清单必须同源，使用 tar.gz，根目录包含 bin/maa、data/lib、data/resource、cache 与 manifest.json，禁止链接和特殊文件。校验下载哈希后执行候选程序，清单发布者必须可信。APK 下载及重定向仅允许代码列出的官方 HTTPS 主机，直连并检查实际 IP。模拟模式使用独立数据目录，禁止与正式服务共用。
- 以服务用户运行 `deploy/backup-db.sh` 或 `maa-ezgui backup --dest /path/to/new.db` 创建 SQLite 在线快照。目标文件须不存在。恢复时先停面板服务，保留原数据库及 WAL 文件，使用一致快照恢复。

## 排程与旧安装迁移

面板启动时立即检查，随后每个整分钟检查。停机期间不会运行任务，重启后按保存的游标补入错过的时段。首次应用前，旧版已启用的日、周计划仍按原补偿窗口运行。只保存模板不会启动新排程。手动 `maa-ezgui enqueue` 仍可执行一次检查，旧安装参数 `--enable-timer` 仅提示已废弃。

- 从旧版面板升级时，`deploy.sh` 在新版本健康检查通过后停用安装在 `/etc/systemd/system/` 的 `maa-ezgui-enqueue.timer`，保留文件供核对。离线演练、升级失败和回滚不执行清理。仅替换二进制或看到清理警告时，管理员应核对旧单元，若存在则执行 `sudo systemctl disable --now maa-ezgui-enqueue.timer`。等配套的 `maa-ezgui-enqueue.service` 执行完毕后可归档这两个文件并执行 `sudo systemctl daemon-reload`。
- 更早的 `maa-daily.timer` 与 `run-daily.sh` 独立运行，升级脚本不会操作它们。仍由旧脚本执行任务时，先不要应用同一排程。正式切换由管理员等旧任务结束、停用旧脚本的定时触发后再应用序列。保留原脚本、配置和日志，回退前先等面板空闲并停止面板服务。

## 授权发布

仅在明确获准发布后，在构建机运行 `make deploy HOST=<已授权主机> CONFIRM_DEPLOY=1`。需要具有发布权限的 SSH 用户，目标端须已配置前述目录、工具、权限与服务。脚本上传并校验摘要和架构，通过本地控制套接字等待空闲并预留设备，在线备份后原子切换 current，重启服务并检查回环端口 8088 的两个健康探针。失败自动恢复上一个链接。首次发布没有旧版，失败时停止服务。手动回退使用 `make rollback HOST=<已授权主机> CONFIRM_DEPLOY=1`。回滚仅切换二进制，数据库迁移必须向后兼容。覆盖已存在的发布目录会被拒绝。

## 环境体检（只读 `doctor`）

部署前或提 GitHub Issue 前，可运行只读体检命令收集脱敏诊断报告（不修改任何文件、不启停容器、不泄露密码/令牌/内网地址）：

```bash
# 未安装二进制前的独立体检（Bash）
bash deploy/doctor.sh --standalone --markdown

# 已编译或已安装面板后（支持 text / markdown / json）
make doctor
maa-ezgui doctor --format markdown
maa-ezgui doctor --format json
```

检查涵盖宿主机内核与虚拟化、`/dev/binderfs` 与 `memfd`、Docker / Compose 与容器状态、`adb` / `aapt` / `apksigner`、`maa-cli` 与托管版本、磁盘余量、`8088`/`5555`/`8000` 端口及公网暴露告警、`maa-ezgui` 最小权限与 systemd 状态；无 `fail` 项退出码为 `0`，存在 `fail` 项返回 `1`。

## 参考 Compose 栈与一键安装

Debian / Ubuntu systemd 主机首次安装可用 `deploy/bootstrap.sh`。从仓库根目录运行，按提示检查 Binder、补齐依赖、调用安装器并预拉取 Redroid 镜像。缺少设备、无 GPU、使用 ARM64 或需要提交脱敏 Issue 时，先看[排障手册](../docs/TROUBLESHOOTING.md)。

```bash
bash deploy/bootstrap.sh --dry-run
sudo bash deploy/bootstrap.sh --binary ./dist/maa-ezgui
```

默认从面板按需开机。首次安装游戏可显式传 `--start-redroid`。访问 `http://localhost:8088` 设置管理员密码，从「屏幕」进入投屏，登录游戏并验证单次任务后再应用生效序列。更多选项见 `bash deploy/bootstrap.sh --help`。

仓库提供经实机验证的参考配置与幂等安装脚本：

- `deploy/docker-compose.yml` + `deploy/.env.example`：Redroid 13 与 Android 13 兼容 `ws-scrcpy 1.19-ws8`（默认仅绑定 `127.0.0.1:5555` 与 `127.0.0.1:8000`，默认 `restart: "no"` 由面板按需启停；无 GPU 主机可移除 `/dev/dri` 挂载并设置 `REDROID_GPU_MODE=guest`）。
- `deploy/install.sh`：首次在全新 Linux systemd 主机上完成最小权限账号、受限 Docker Helper、sudoers、参考栈、systemd 单元与面板二进制安装（保留已有服务环境，参考栈仅按硬件调整必要的 `.env` 字段）。

```bash
# 无 root 预演安装步骤
bash deploy/install.sh --dry-run

# 正式首次安装（需先构建 dist/maa-ezgui 或通过 --binary 指定）
sudo bash deploy/install.sh --binary ./dist/maa-ezgui
```

## 环境兼容性与真机踩坑记录

详见 [docs/COMPATIBILITY.md](../docs/COMPATIBILITY.md)（包含 Redroid Android 13 DNS CNAME、`ws-scrcpy` 冷启动重试、设备故障入库与 `maa-cli` 离线目录等真机兼容性说明）。

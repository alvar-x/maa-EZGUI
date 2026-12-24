# 安装与运行排障

先在面板所在的 Linux 系统运行 `bash deploy/doctor.sh --standalone`。安装前缺少依赖会显示 `fail`。设备休眠或首次开机前没有容器时出现相应的 `warn` 属正常情况。面板已启动时，先在「故障信息」查看本次错误。

## 排程没有运行

确认「任务与排程」里的序列已应用，核对时区和下次运行时间。面板启动时立即检查错过的时段，之后每个整分钟检查。关闭网页不影响排程。若任务已入队，先检查是否仍在手操投屏或有其他任务占用设备。若没有入队，请管理员检查 `maa-ezgui.service` 的运行状态和日志。

## 支持环境

| 项目 | 基线与适配 |
| --- | --- |
| 系统 | Debian / Ubuntu，运行中的 systemd、Docker Engine 和 Compose v2 插件。Proxmox LXC 需由宿主机传入设备 |
| 内核 | Android Binder 三个字符设备、binderfs 或传统设备路径、memfd |
| 架构 | amd64 实机基线。arm64 用 `make build ARCH=arm64`、同架构 CLI/Core，设置 `REDROID_IMAGE=redroid/redroid:13.0.0-latest` 并删除 Compose 的三条 `ro.product.cpu.abilist*` 覆盖 |
| 图形 | `host` 需可访问的 `/dev/dri` 渲染节点。无 GPU 时设 `REDROID_GPU_MODE=guest` 并移除 `/dev/dri:/dev/dri` 挂载 |
| 设备与投屏 | Redroid 13，amd64 默认 `erstt/redroid:13.0.0_ndk_ChromeOS`，投屏用 `maa-ezgui-ws-scrcpy:1.19-ws8` |
| 任务 | [maa-cli](https://github.com/MaaAssistantArknights/maa-cli) >= 0.7.8，配套 MaaCore 与资源。系统模式默认 `/usr/local/bin/maa`，服务数据在 `/var/lib/maa-ezgui/.local/share/maa` |

以下命令按默认路径编写。Docker 管理命令仅供宿主机管理员排查。修改栈前等任务空闲，再从面板关闭设备。用 `sudoedit /srv/stacks/redroid/.env /srv/stacks/redroid/docker-compose.yml` 修改配置，下次从面板开机生效。不要删除 `data/`。

## 1. 开机失败，缺少 Binder

**原因**　内核未加载驱动、binderfs 只有控制节点，或 LXC 没有拿到所需设备。

**验证**　在运行 Docker 的系统检查三个设备。每项都应在其中一个目录中显示为字符设备（权限首字母为 `c`）。

```bash
for name in binder hwbinder vndbinder; do
  ls -l "/dev/binderfs/$name" 2>/dev/null || ls -l "/dev/$name"
done
grep -w binder /proc/filesystems
```

**处理**

- PVE LXC 请先确认目标 CT 编号，检查宿主机的 `maa-ezgui-binder-<ID>.service` 和 `pve-container@<ID>.service` 日志。按[宿主机安装说明](../deploy/README.md#pve-lxc)适配已停止的 CT。不要在容器内加载内核模块。**注意：Linux 内核每次重启宿主机都会动态分配 `binderfs` 主设备号（例如从 `511` 变为 `237`），禁止在 `lxc.conf` 中手工写死 `c 511:* rwm` 静态设备号**；`pve-setup.sh` 生成的开机服务会在每次启动 CT 前动态生成真实主设备号规则，宿主机重启后自动恢复。CT 中只有传统路径的三个设备也可以工作。若权限被拒绝，请核对 UID 映射及实际设备号，避免放行全部设备。
- 裸机和虚拟机使用 `bootstrap.sh` 自动准备缺失的设备。只有 `binder-control` 时检查 `maa-ezgui-binder.service` 日志。Ubuntu 会尝试安装匹配运行内核的额外模块包。若当前内核不提供 BinderFS，请更换支持它的内核。使用自定义 Compose 时检查三个设备挂载源和系统实际路径一致。
- 设备文件存在仍可能受 cgroup 权限限制。安装器会实际尝试打开三个节点并创建匿名内存文件，最终以 Android 能否正常启动为准。

## 2. ADB 连接失败或端口不通

**原因**　容器默认 `restart: "no"`，休眠时不会监听。开机后还需等待 Android 和包管理器就绪。

**验证**　先在「总览」或「屏幕」开机。在面板主机上检查下列输出，应依次看到 `redroid`、`device`、`1` 和 `package:` 路径。

```bash
(cd /srv/stacks/redroid && sudo docker compose ps --services --status running)
adb -s 127.0.0.1:5555 get-state
adb -s 127.0.0.1:5555 shell getprop sys.boot_completed
adb -s 127.0.0.1:5555 shell pm path android
```

**处理**　已开机但未连接时执行 `adb connect 127.0.0.1:5555` 后重查。冷启动允许约 120 秒。容器退出时先查退出码与日志：`sudo docker inspect --format '{{.State.Status}} exit={{.State.ExitCode}} oom={{.State.OOMKilled}}' redroid` 及 `sudo docker logs --tail 80 redroid`，按第 1 节和环境表检查 Binder、GPU 和架构。若在 PVE 非特权 LXC 中出现启动数十毫秒即退出（例如退出码 `129` 且日志为空、非 OOM），请不要仅凭退出码定因，参阅[兼容性记录 2.8 节](COMPATIBILITY.md#28-pve-非特权-lxc-内-redroid-13-启动约-23ms-退出退出码-129待特权-lxc-受控验收)核对 LXC 类型与 `/init` 启动条件（强隔离场景建议使用独立 VM）。

## 3. Android 已启动，面板仍报 DNS 超时

**原因**　Redroid 13 的 `ping` 可能显示 CDN 的 CNAME，也可能被网络丢弃 ICMP 回包。旧版本可能误判域名。

**验证**　执行 `adb -s 127.0.0.1:5555 shell ping -c 1 -W 2 ak-conf.hypergryph.com`。退出码为 0，或首行出现 `PING 别名 (地址)`，面板就会判定解析成功。`unknown host` 或 `bad address` 才提示解析失败。

**处理**　若已经解析成功，检查面板版本并按[发布说明](../deploy/README.md)升级。确有失败时用 `sudoedit /srv/stacks/redroid/.env` 设置可达的 DNS，例如下列参考值。检查防火墙和容器出口，重新开机并复测。

```dotenv
REDROID_DNS1=223.5.5.5
REDROID_DNS2=119.29.29.29
```

## 4. 投屏返回 502、白屏或有控件但画面灰色

**原因**　冷启动会等待容器内 ADB 和 HTTP 上游就绪，最长约 15 秒。Android 13 上旧版 `1.19-ws2` 调用 `IDisplayManager.getDisplayIds` 还可能抛出 `NoSuchMethodException`，导致没有视频帧。

**验证**　从面板启动屏幕后在本机检查镜像、ADB 状态及设备日志。若仅反代后白屏，检查反代对 `/screen-proxy/` 和根路径 WebSocket Upgrade 的支持，保留同源与认证检查。

```bash
sudo docker inspect --format '{{.Config.Image}}' ws-scrcpy
sudo docker exec ws-scrcpy adb devices
adb -s 127.0.0.1:5555 logcat -d | grep -E 'getDisplayIds|scrcpy' | tail -20
```

**处理**　短暂 502 可等就绪后重新打开「启动屏幕」。独立安装可用以下命令重建旧版镜像（源码仓库中可改用 `deploy/Dockerfile.ws-scrcpy`），设置 `WS_SCRCPY_IMAGE=maa-ezgui-ws-scrcpy:1.19-ws8`，确认 Compose 使用该变量。关闭并重新开启面板投屏。

```bash
sudo docker build -t maa-ezgui-ws-scrcpy:1.19-ws8 - < /srv/stacks/redroid/Dockerfile.ws-scrcpy
sudoedit /srv/stacks/redroid/.env /srv/stacks/redroid/docker-compose.yml
```

## 5. MAA 连接后报 TouchModeNotAvailable 或 SIGSEGV

**原因**　Redroid 13 无头环境可能无法初始化默认 minitouch。面板会为每次运行生成独立的 `$MAA_CONFIG_DIR/profiles/default.toml`。

**验证**　检查出错运行对应的文件，确认版本和以下选项。

```bash
sudo find /var/lib/maa-ezgui/attempts -path '*/config/profiles/default.toml' \
  -exec grep -H -E 'preset|touch_mode|cpu_ocr' {} +
/opt/maa-ezgui/current/maa-ezgui version
```

**处理**　手动复现时先指定独立的测试配置目录，再用 `nano "${MAA_CONFIG_DIR:?}/profiles/default.toml"` 编辑测试配置，按下列节合并。面板每次重新生成配置，旧面板需升级后再试单次任务。系统模式还需确保服务账号可读取 Core 和资源，`ProtectHome=yes` 会隔离其他用户的家目录。

```toml
[connection]
preset = "ADB"
[static_options]
cpu_ocr = true
[instance_options]
touch_mode = "ADB"
```

## 6. 面板操作 Docker 时提示权限不足

**原因**　服务只允许通过受限 helper 和指定 sudoers 规则操作容器。以普通账号执行 doctor 时无法读取 sudoers 也可能提示警告。

**验证**　服务账号不得属于 `docker` 组。两个文件应分别为 `root:root 755` 和 `root:root 440`。

```bash
id -Gn maa-ezgui
sudo stat -c '%U:%G %a %n' /opt/maa-ezgui/helpers/docker /etc/sudoers.d/maa-ezgui
sudo visudo -cf /etc/sudoers.d/maa-ezgui
sudo -u maa-ezgui /opt/maa-ezgui/helpers/docker compose --profile web ps --services --status running
```

**处理**　若误加了附加组，管理员执行 `sudo gpasswd -d maa-ezgui docker`，在获准的空闲维护窗口执行 `sudo systemctl restart maa-ezgui.service` 刷新进程组权限。确认目录和文件由 root 控制且无符号链接，再从可信仓库恢复规则并重复验证。

```bash
sudo visudo -cf deploy/sudoers.d-maa-ezgui &&
  sudo install -o root -g root -m 0440 deploy/sudoers.d-maa-ezgui /etc/sudoers.d/maa-ezgui
sudo install -o root -g root -m 0755 deploy/maa-ezgui-docker-helper.sh /opt/maa-ezgui/helpers/docker
```

## 7. 面板不可达或 doctor 报端口通配监听

**原因**　面板未就绪、端口冲突，或 Compose 省略了绑定地址。`0.0.0.0` 和 `[::]` 可能将未认证的 ADB 或投屏上游暴露到外部。

**验证**　面板探针应返回 HTTP 200。设备运行时还要检查 Docker 发布的端口，不能只依赖 `ss`。

```bash
curl -fsS http://127.0.0.1:8088/health/ready
ss -lnt | grep -E ':(8088|5555|8000)\b'
sudo docker ps --format '{{.Names}} {{.Ports}}'
```

**处理**　若发现暴露，立即限制外部访问。用 `sudoedit /srv/stacks/redroid/.env` 设 `REDROID_ADB_BIND=127.0.0.1` 和 `WS_SCRCPY_BIND=127.0.0.1`。确认栈应用这两个变量，关机再开机后复查。仅允许可信网络访问面板，首次访问立即设置管理员密码。投屏一律经 `:8088` 登录后进入「屏幕」。面板仍不可用时查 `sudo journalctl -u maa-ezgui.service -n 50 --no-pager`。

## 8. MAA 下载中断或 B 服 APK 拒绝安装

**原因**　默认 MAA 更新优先访问 `api.maa.plus`，失败回退 GitHub Releases。网络中断可能留下 `.partial`。B 服 APK 需要本地验签工具。官方源可省略证书指纹，自定义清单必须配置。

**验证**　在面板主机检查网络、磁盘和工具。最后一条只检查是否设置指纹，不输出内容。

```bash
curl -fsS --max-time 10 -o /dev/null https://api.maa.plus/MaaAssistantArknights/api/version/stable.json
df -h /var/lib/maa-ezgui
sudo find /var/lib/maa-ezgui/maa -name '*.partial'
command -v aapt apksigner
sudo grep -q '^MAA_EZGUI_APK_CERT_SHA256=.' /etc/maa-ezgui/environment && echo configured
```

**处理**　恢复网络或修正面板更新代理后重试同版本，保留 `maa/download-cache/` 中的断点文件供续传。自定义清单优先于默认来源。

- 若面板显示 `system` 或读取 MaaCore 版本失败，在服务工作目录运行 `sudo -u maa-ezgui -H /usr/local/bin/maa version`。若系统版 Core 缺少 `libatomic.so.1`，安装 `libatomic1` 后重新检查更新。
- APK 工具缺失时执行 `sudo apt-get install aapt apksigner`。首次安装请手动点击「立即更新 APK」。如需固定证书，用 `sudoedit /etc/maa-ezgui/environment` 设置 `MAA_EZGUI_APK_CERT_SHA256`，填入已独立核验的已安装 B 服签名证书 SHA-256（64 位十六进制）。禁止从候选 APK 取值或跳过校验。
- 环境文件变更后，仅在任务空闲且获准维护时运行 `sudo systemctl restart maa-ezgui.service`。仍失败时核对包名 `com.hypergryph.arknights.bilibili`、`arm64-v8a`、签名与 `versionCode`。

## 提交脱敏 Issue

运行 `maa-ezgui doctor --format markdown`。若命令不在 PATH，按安装状态任选一条。

```bash
/opt/maa-ezgui/current/maa-ezgui doctor --format markdown
bash deploy/doctor.sh --standalone --format markdown
```

即使存在 `fail`，也可使用已输出的报告。在 GitHub 选择「故障报告」，附面板版本、设备开关机状态、复现步骤、预期和实际结果。提交前人工检查正文与附件，移除密码、令牌、Cookie、内网地址、主机名和账号。不要上传完整环境文件、数据库、原始日志或游戏截图。

## 异常通知与诊断包

在设置页展开「异常通知」，填好需要的渠道后保存。清空某个渠道的全部字段再保存即可关闭。可同时配置以下渠道。

- Webhook 支持通用 JSON、Bark 和飞书，建议使用 HTTPS。
- Telegram 需要 Bot Token 和 Chat ID。更换会话时重新输入令牌。
- 邮件需要公网 SMTP 域名、发件邮箱、授权码和一个收件邮箱。服务器需支持 TLS 465 和 PLAIN 认证，登录账号为发件邮箱。更换服务器或发件人时重新输入授权码。

通知直连公网，不使用更新代理。密钥在设置接口中隐藏，保存在本机 SQLite，请保护数据库和备份。通知仅发送固定摘要及必要的故障标识，不附原始日志、截图或文件路径。投递失败可在面板服务日志中查找「通知未送达」，不自动重试。

- 任务、设备或更新异常产生故障时通知。只有故障摘要或 MAA 标准输出、错误输出末尾各 64 KiB 出现明确字样时，才提示可能需要重新登录或强制更新。仅游戏画面出现提示时无法识别。
- 面板每分钟检查一次。连续 3 次执行最终失败时提醒，成功后重新计数，取消和重试不计。过期或被日期排班独占跳过的排程按次检查汇总，排队等待不计。数据盘剩余空间低于 5 GiB 时提醒，恢复后再次跌破才会再次提醒。

故障详情中的「下载脱敏诊断包」会在本地保存 ZIP。包内仅有 report.json，包含故障分类、可识别的版本、受限环境检查结果、各日志末尾最多 256 KiB 的匹配统计和排查建议。英文原文和复制内容保留在面板，诊断包不含截图、原始日志或配置，不会自动上传。分享前请人工复核。

#!/usr/bin/env bash
# Guided first installation. All privileged file and service setup belongs to install.sh.
set -euo pipefail
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
src=$(cd -- "$(dirname -- "${BASH_SOURCE[0]:-$0}")" && pwd -P)
stack=/srv/stacks/redroid
dry=0 yes=0 apt=1 pull=1 start=0 prepare_maa=1 build_screen=1 release_set=0
repo=${MAA_EZGUI_REPO:-alvar-x/maa-EZGUI}
release=latest
binary=''
workspace=''
local_stack=0
if [[ -f $src/install.sh && -f $src/doctor.sh && -f $src/docker-compose.yml ]]; then local_stack=1; fi
installer=(--check-devices)
usage() {
  cat <<'USAGE'
Usage: bash bootstrap.sh [options]   (standalone or inside deploy/)
  --repo OWNER/REPO         GitHub repository (MAA_EZGUI_REPO or alvar-x/maa-EZGUI)
  --release TAG|latest      Release to download if local files are missing
  Interactive defaults: Enter or yes to accept, no to skip optional steps.
  --skip-maa-cli            Manage maa-cli, Core and resources yourself
  --dry-run                 Read-only preflight and plan, no root required
  -y, --yes                 Confirm packages, installation, pull and requested start
  --binary PATH             Panel executable (default local build or verified release)
  --version VER             Release name (default derived from binary checksum)
  --skip-apt                Manage Debian/Ubuntu packages yourself
  --skip-pull               Skip the Redroid pre-pull
  --skip-build-ws-scrcpy    Skip the local screen image build
  --start-redroid           Start Redroid once for setup (default on demand)
  -h, --help                Show this help
USAGE
}
die() { echo "安装中止：$*" >&2; exit 1; }
while (($#)); do
  case $1 in
    -h|--help) usage; exit 0 ;;
    -y|--yes) yes=1 ;;
    --dry-run) dry=1; installer+=("$1") ;;
    --skip-apt) apt=0 ;;
    --skip-maa-cli) prepare_maa=0 ;;
    --repo|--release)
      (($# >= 2)) && [[ -n $2 && $2 != -* ]] || die "Missing value for $1."
      if [[ $1 == --repo ]]; then repo=$2; else release=$2; release_set=1; fi
      shift ;;
    --skip-pull) pull=0 ;;
    --start-redroid) start=1 ;;
    --skip-build-ws-scrcpy) build_screen=0 ;;
    --enable-timer) echo 'Deprecated: --enable-timer is ignored. The panel schedules applied sequences automatically.' >&2 ;;
    --binary|--version)
      (($# >= 2)) && [[ -n $2 && $2 != -* ]] || die "Missing value for $1."
      if [[ $1 == --binary ]]; then
        binary=$2
        [[ -f $2 && -x $2 ]] || die 'Provide an executable regular file with --binary.'
      else
        [[ $2 =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]] || die 'Invalid release name.'
        installer+=("$1" "$2")
      fi
      shift ;;
    *) usage >&2; exit 2 ;;
  esac
  shift
done

[[ $repo =~ ^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_][A-Za-z0-9._-]*$ ]] || die '无效的 GitHub 仓库名。'
[[ $release =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || die '无效的发布标签。'
approved() {
  local answer
  ((dry || yes)) && return 0
  read -r -p "$1 [y/N] " answer && [[ $answer =~ ^[Yy]([Ee][Ss])?$ ]]
}
confirm() { approved "$1" || die '已取消。'; }
show() { printf ' '; printf ' %q' "$@"; printf '\n'; }
# Standalone entry points read only the listen address, never source the service environment.
panel_address() {
  local line host=0.0.0.0 port=8088
  if [[ -f $1 && -r $1 ]]; then
    while IFS= read -r line || [[ -n $line ]]; do
      if [[ $line =~ ^[[:space:]]*MAA_EZGUI_LISTEN[[:space:]]*=[[:space:]]*[\"\']?(\[[0-9a-fA-F:]+\]|[a-zA-Z0-9._-]*):([0-9]{1,5})[\"\']?[[:space:]]*$ ]]; then
        host=${BASH_REMATCH[1]} port=${BASH_REMATCH[2]}
      fi
    done < "$1"
  fi
  case $host in ''|0.0.0.0) host=${2:-127.0.0.1} ;; '[::]') host='[::1]' ;; esac
  printf '%s:%s\n' "$host" "$port"
}
panel=$(panel_address /etc/maa-ezgui/environment)
snapshot() { env -i PATH="$PATH" bash "$src/doctor.sh" --standalone --listen "$panel"; }

echo '1. 主机预检（只读）'
hard=0
if [[ $(uname -s) != Linux ]]; then echo '仅支持 Linux，请在 Debian / Ubuntu 主机运行。'; hard=1; fi
cpu=$(uname -m)
case $cpu in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64; echo 'ARM64 为实验支持，参考栈将改用原生 Redroid 13 镜像并移除 x86 ABI 覆盖。' ;;
  *) die '不支持此处理器，请使用 x86_64 或 aarch64。' ;;
esac
archive=maa-ezgui-linux-$arch.tar.gz
echo "检测架构：$cpu → linux/$arch"
if ! systemctl show --property=Version >/dev/null 2>&1; then
  echo '需要正在运行的 systemd。请在以 systemd 为 PID 1 的主机运行，用 systemctl is-system-running 检查。'
  hard=1
fi
if [[ ! -d /dev/dri ]]; then
  echo '未检测到 /dev/dri。仅对新装或原样参考栈设置 REDROID_GPU_MODE=guest，并移除 DRI 挂载。'
fi
missing=0
for device in binder hwbinder vndbinder; do
  if [[ ! -c /dev/binderfs/$device ]]; then
    if [[ -c /dev/$device ]]; then
      echo "检测到传统设备 /dev/$device，参考栈将自动调整挂载源。自定义栈请手动核对。"
    else
      missing=1
    fi
  fi
done
container=0
if systemd-detect-virt --container --quiet || [[ -e /run/systemd/container || -e /.dockerenv ]]; then
  container=1
fi
if ((missing && container)); then
  echo '容器缺少 Binder。请在 PVE 宿主机运行 pve-setup.sh --ctid 编号，容器内不会加载内核模块。'
  hard=1
elif ((missing)); then
  echo '裸机或虚拟机缺少 Binder，准备检查内核、挂载 binderfs、分配设备并配置开机恢复。'
fi
((dry || !hard)) || die 'Resolve host prerequisites before installing.'
((dry || EUID == 0)) || die 'Run as root or use --dry-run.'

if ((local_stack)); then
  if [[ -z $binary ]]; then
    for candidate in "$src/../dist/maa-ezgui" "$src/../maa-ezgui"; do
      if [[ -f $candidate && -x $candidate ]]; then binary=$candidate; break; fi
    done
  fi
  snapshot || echo '安装前将重新检查缺失的依赖。'
fi

choose_step() {
  local answer
  [[ ${!1} == 1 ]] || return 0
  while true; do
    read -r -p "$2 [Y/n] " answer || die '输入中断，已取消。'
    case ${answer,,} in
      ''|y|yes) return 0 ;;
      n|no) printf -v "$1" 0; return 0 ;;
      *) echo '请输入 yes、no 或直接回车。' >&2 ;;
    esac
  done
}
step_label() { if (($1)); then printf '是'; else printf '否'; fi; }
configure_install() {
  local answer
  if ((!dry && !yes)); then
    if ((!release_set)) && { ((!local_stack)) || [[ -z $binary ]]; }; then
      while true; do
        read -r -p '发行版本 [latest]（回车或 yes 保留，也可输入标签，如 v0.1）： ' answer || die '输入中断，已取消。'
        case ${answer,,} in
          ''|y|yes) break ;;
          n|no) echo '请直接输入版本标签。' >&2; continue ;;
        esac
        if [[ $answer =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]]; then release=$answer; break; fi
        echo '无效的版本标签，请重新输入。' >&2
      done
    fi
    choose_step apt '用 APT 补齐缺失依赖？'
    choose_step build_screen '构建本地 ws-scrcpy 投屏镜像？'
    choose_step prepare_maa '缺少 MAA 时准备 maa-cli、Core 和资源？'
    choose_step pull '预拉取 Redroid 镜像？'
  fi
  if ((!build_screen)); then installer+=(--skip-build-ws-scrcpy); fi
  base="https://github.com/$repo/releases/download/$release"
  if [[ $release == latest ]]; then base="https://github.com/$repo/releases/latest/download"; fi
  if ((local_stack)) && [[ -n $binary ]]; then
    echo "使用本地安装包：$binary"
  else
    echo "发布包地址：$base/$archive"
  fi
  echo "APT 补依赖：$(step_label "$apt")，构建投屏镜像：$(step_label "$build_screen")，准备 MAA：$(step_label "$prepare_maa")，预拉取 Redroid：$(step_label "$pull")，立即启动 Redroid：$(step_label "$start")"
  confirm '确认以上安装选项并继续？'
}
configure_install
echo '2. 基础依赖'
# Probe without writing apt caches or trusting a caller-selected Docker context.
distro=$(awk -F= '$1=="ID" {gsub(/"/,"",$2);print $2}' /etc/os-release 2>/dev/null || true)
case $distro in
  debian|ubuntu) ;;
  *) echo '当前系统不是 Debian 或 Ubuntu，请手动安装对应依赖。'; apt=0 ;;
esac
required=() optional=() compose_fallback=0
for package in zlib1g libatomic1 libgomp1 libstdc++6 libgl1 iproute2 util-linux passwd; do
  if [[ $(dpkg-query -W -f='${db:Status-Status}' "$package" 2>/dev/null || true) != installed ]]; then
    required+=("$package")
  fi
done
if ((missing && !container)); then
  command -v modprobe >/dev/null || required+=(kmod)
  if [[ $distro == ubuntu ]] && ! grep -qw binder /proc/filesystems && ! modinfo binder_linux >/dev/null 2>&1; then
    optional+=("linux-modules-extra-$(uname -r)")
  fi
fi
if [[ ! -x /usr/bin/docker ]] || ! command -v dockerd >/dev/null; then required+=(docker.io); fi
env -i PATH=/usr/bin:/bin HOME=/proc/self DOCKER_CONFIG=/proc/self /usr/bin/docker compose version >/dev/null 2>&1 || required+=(docker-compose-plugin)
command -v adb >/dev/null || required+=(adb)
command -v curl >/dev/null || required+=(curl)
if [[ ! -x /usr/bin/sudo ]] || ! command -v visudo >/dev/null; then required+=(sudo); fi
[[ -s /etc/ssl/certs/ca-certificates.crt ]] || required+=(ca-certificates)
python3 -I -B -c 'import tarfile, json' 2>/dev/null || required+=(python3)
for tool in aapt apksigner; do command -v "$tool" >/dev/null || optional+=("$tool"); done
echo "缺少的必需软件包：${required[*]:-无}"
echo "可选软件包（软件源提供时安装）：${optional[*]:-无}"
available() {
  LC_ALL=C apt-cache -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= policy "$1" 2>/dev/null |
    awk '$1=="Candidate:" && $2!="(none)" {ok=1} END {exit !ok}'
}
if ((!apt)); then
  echo '已跳过 APT 安装。'
  if [[ " ${required[*]} " == *' docker-compose-plugin '* ]]; then
    echo 'Docker 引擎和 Compose 插件安装说明： https://docs.docker.com/engine/install/'
  fi
elif ((${#required[@]} + ${#optional[@]})); then
  confirm '更新 APT 软件包索引并安装上述缺失的依赖？'
  show apt-get update
  if ((!dry)); then apt-get update; fi
  packages=()
  for pkg in "${required[@]}"; do
    case $pkg in
      docker-compose-plugin)
        if available docker-compose-v2 && ! dpkg-query -W docker-ce-cli >/dev/null 2>&1; then pkg=docker-compose-v2
        elif ! available docker-compose-plugin; then
          compose_fallback=1
          echo '软件源缺少 Compose v2，将下载官方固定版本并验证 SHA-256。'
          continue
        fi ;;
      adb) if ! available adb && available android-tools-adb; then pkg=android-tools-adb; fi ;;
    esac
    packages+=("$pkg")
  done
  for pkg in "${optional[@]}"; do
    if available "$pkg"; then packages+=("$pkg"); else echo "软件源未提供此可选包，已跳过：$pkg"; fi
  done
  if ((${#packages[@]})); then
    show DEBIAN_FRONTEND=noninteractive apt-get install -y --no-remove "${packages[@]}"
    if ((!dry)); then DEBIAN_FRONTEND=noninteractive apt-get install -y --no-remove "${packages[@]}"; fi
  fi
fi
# Never unpack archive paths with tar as root. Accept regular files and
# directories only, with bounded sizes, unique relative names and fixed modes.
unpack() {
  python3 -I -B - "$1" "$2" <<'PY'
import pathlib, shutil, sys, tarfile
root = pathlib.Path(sys.argv[2])
root.mkdir(mode=0o700)
seen = set()
size = 0
with tarfile.open(sys.argv[1], "r:gz") as archive:
    for entry in archive:
        name = entry.name
        size += entry.size
        if (not name or name.startswith("/") or "\\" in name or
                any(part in ("", ".", "..") for part in name.split("/")) or
                not name.isprintable() or name in seen or len(seen) >= 256 or
                entry.size < 0 or size > 512 * 1024 * 1024 or
                not (entry.isdir() or entry.isreg()) or entry.issparse()):
            sys.exit("拒绝不安全的压缩包条目")
        seen.add(name)
        dest = root / name
        if entry.isdir():
            dest.mkdir(parents=True, exist_ok=True)
            continue
        dest.parent.mkdir(parents=True, exist_ok=True)
        with archive.extractfile(entry) as src, dest.open("xb") as out:
            shutil.copyfileobj(src, out)
        dest.chmod(0o755 if name in ("maa", "maa-ezgui") or name.endswith(".sh") else 0o644)
PY
}
temp_dir() {
  if [[ -z $workspace ]]; then
    workspace=$(mktemp -d /tmp/maa-ezgui.XXXXXXXX)
    trap 'rm -rf -- "$workspace"' EXIT
  fi
}
# Both entry points can be downloaded alone. Keep their download helpers identical.
download() {
  local url=$1 dest=$2 remaining=14400 retries=2 restarted=0
  local deadline=$((SECONDS + remaining)) status rc meter=()
  [[ -t 2 ]] || meter=(--silent --show-error)
  while ((remaining > 0)); do
    rc=0
    status=$(curl -q --fail --location --proto '=https' --proto-redir '=https' \
      --connect-timeout 20 --max-time "$remaining" --speed-limit 1024 --speed-time 600 \
      -C - "${meter[@]}" --write-out '%{http_code}' --output "$dest" "$url") || rc=$?
    if [[ $status == 416 || $rc == 33 ]]; then
      rm -f -- "$dest" || return 1
      ((restarted == 0)) || break
      restarted=1
      echo "${dest##*/} 无法续传，重新下载。" >&2
    elif ((rc == 0)); then
      return 0
    else
      ((retries > 0 && rc < 128 && SECONDS + 1 < deadline)) || break
      retries=$((retries - 1))
      echo "${dest##*/} 下载中断，正在重试续传。" >&2
      sleep 1
    fi
    remaining=$((deadline - SECONDS))
  done
  echo "${dest##*/} 下载失败或已超时，请检查网络后重试。" >&2
  return 1
}
verify() {
  if [[ $1 =~ ^[a-fA-F0-9]{64}$ ]] && printf '%s  %s\n' "$1" "$2" | sha256sum --check --status -; then
    return 0
  fi
  rm -f -- "$2"
  return 1
}

# A broken local plugin takes precedence even after installing the APT package.
compose_ready() {
  env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker compose version
}
if ((apt && !dry)); then
  if compose_ready >/dev/null 2>&1; then
    compose_fallback=0
  else
    compose_fallback=1
    echo 'Compose v2 仍不可用，将尝试安装已校验的官方插件。'
  fi
fi
replace_compose() (
  local dir=${plugin%/*} staged backup path mode
  for path in /usr /usr/local /usr/local/lib /usr/local/lib/docker "$dir"; do
    [[ ! -L $path ]] || die "插件目录不能是符号链接：$path"
    [[ -e $path ]] || continue
    [[ -d $path && $(stat -c %u -- "$path") == 0 ]] || die "插件目录不安全：$path"
    mode=$(stat -c %a -- "$path")
    (( (8#$mode & 8#022) == 0 )) || die "插件目录可被其他用户写入：$path"
  done
  umask 022
  mkdir -p -- "$dir"
  if [[ -e $plugin || -L $plugin ]]; then
    [[ -f $plugin && ! -L $plugin && $(stat -c %u -- "$plugin") == 0 ]] ||
      die '仅可替换 root 拥有的普通 Compose 插件文件。'
    backup=$(mktemp "$dir/.docker-compose.backup.XXXXXXXX")
    cp -p -- "$plugin" "$backup"
    echo "已备份原有 Compose 插件至 $backup"
  fi
  staged=$(mktemp "$dir/.docker-compose.XXXXXXXX")
  trap 'rm -f -- "$staged"' EXIT
  install -m 0755 "$workspace/compose" "$staged"
  mv -Tf -- "$staged" "$plugin"
)

# Debian 12 may offer only docker-compose v1. Use a system plugin so
# the restricted Docker helper sees it even with an empty environment.
if ((compose_fallback)); then
  case $arch in
    amd64) sum=dba9d98e1ba5bfe11d88c99b9bd32fc4a0624a30fafe68eea34d61a3e42fd372 ;;
    arm64) sum=d26373b19e89160546d15407516cc59f453030d9bc5b43ba7faf16f7b4980137 ;;
  esac
  plugin=/usr/local/lib/docker/cli-plugins/docker-compose
  confirm '安装 Docker 官方 Compose v2.40.3 插件？'
  if ((!dry)); then
    temp_dir
    download "https://github.com/docker/compose/releases/download/v2.40.3/docker-compose-linux-$cpu" "$workspace/compose"
    verify "$sum" "$workspace/compose" || die 'Compose 校验失败'
    replace_compose
  fi
fi
if ((!dry)); then
  compose_ready || die 'Compose 插件不可用'
  if ! systemctl is-active --quiet docker.service || ! systemctl is-enabled --quiet docker.service; then
    confirm '启用并启动本机 Docker 服务？'
    systemctl enable --now docker.service
  fi
fi

echo '3. 面板与参考栈'
if ((!local_stack)) || [[ -z $binary ]]; then
  echo "下载 $base/$archive 和 $base/SHA256SUMS"
  echo '核对唯一匹配的 SHA-256，拒绝路径穿越、链接或特殊文件，再解包到私有临时目录。'
  confirm '下载并校验发布包？'
  if ((dry)); then
    src='<临时目录>/bundle/deploy'
    binary=${binary:-<临时目录>/bundle/maa-ezgui}
  else
    temp_dir
    download "$base/SHA256SUMS" "$workspace/SHA256SUMS"
    download "$base/$archive" "$workspace/$archive"
    digest=$(awk -v name="$archive" 'NF==2 && $2==name {print $1}' "$workspace/SHA256SUMS")
    verify "$digest" "$workspace/$archive" || die '发布包 SHA-256 缺失、重复或不匹配。'
    unpack "$workspace/$archive" "$workspace/bundle" || die '发布包不安全或已损坏。'
    src="$workspace/bundle/deploy"
    binary=${binary:-$workspace/bundle/maa-ezgui}
    [[ -f $src/install.sh && -f $src/doctor.sh && -f $binary && -x $binary ]] || die '发布包不完整。'
  fi
fi
if ((missing && !container && !dry)); then
  confirm '准备本机 Binder 设备并在重启时恢复？'
  [[ -f $src/binder.py ]] || die '缺少 binder.py，请使用配套发布包。'
  install -D -m 0644 "$src/binder.py" /usr/local/lib/maa-ezgui/binder.py
  install -m 0644 /dev/stdin /etc/systemd/system/maa-ezgui-binder.service <<'UNIT'
[Unit]
Description=Prepare Android Binder devices for maa-EZGUI
Before=maa-ezgui.service
[Service]
Type=oneshot
ExecStart=/usr/bin/python3 -I -B /usr/local/lib/maa-ezgui/binder.py
RemainAfterExit=yes
[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable --now maa-ezgui-binder.service || die 'Binder 准备失败，请确认内核包含 binder_linux 和 binderfs。'
fi
if ((!dry)); then
  python3 -I -B - <<'CHECK'
import os, stat
try:
    os.close(os.memfd_create("maa-check"))
    for name in ("binder", "hwbinder", "vndbinder"):
        path = "/dev/binderfs/" + name
        if not os.path.exists(path):
            path = "/dev/" + name
        if not stat.S_ISCHR(os.lstat(path).st_mode):
            raise SystemExit(f"不是 Binder 字符设备：{path}")
        os.close(os.open(path, os.O_RDWR | os.O_NOFOLLOW))
except (OSError, AttributeError) as exc:
    raise SystemExit(f"无法使用 memfd 或 Binder：{exc}。请检查内核、设备映射和 cgroup 权限。")
CHECK
fi
installer+=(--binary "$binary")
echo '检查 Compose 端口、按需启动策略和设备挂载，安装受限 helper、面板服务和可选投屏镜像。'
show bash "$src/install.sh" "${installer[@]}"
if ((dry)); then
  if [[ -f $src/install.sh && -x $binary ]]; then
    env -i PATH="$PATH" bash "$src/install.sh" "${installer[@]}"
  else
    echo '验证 sudoers，安装受限 helper，启动面板并检查 /health/ready。'
  fi
else
  # install.sh runs the mandatory preflight after repairing safe mode drift.
  confirm '安装参考栈并启动面板服务？'
  env -i PATH="$PATH" bash "$src/install.sh" "${installer[@]}"
fi

# Run the monitor as the service user too, including all filesystem probes.
install_maa() {
  local watcher rc=0
  sudo -u maa-ezgui env HOME=/var/lib/maa-ezgui /usr/bin/python3 -I -B - 14400 600 \
    /usr/local/bin/maa --batch install --force stable --test-time 0 <<'MONITOR' &
import errno, os, select, signal, subprocess, sys, time, tty

limit, stall = map(float, sys.argv[1:3])
os.chdir(os.environ["HOME"])
interrupted = False

def interrupt(signum, frame):
    global interrupted
    interrupted = True

for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)

def snapshot():
    files = {}
    for root in (".cache/maa", ".local/share/maa"):
        for folder, _, names in os.walk(root):
            for name in names:
                path = os.path.join(folder, name)
                try:
                    info = os.lstat(path)
                except OSError:  # Files can move during download or extraction.
                    continue
                files[path] = (info.st_size, info.st_mtime_ns)
    return files

# Keep the CLI's terminal progress meter and forward even partial lines.
if sys.stderr.isatty():
    reader, writer = os.openpty()
    tty.setraw(writer)
else:
    reader, writer = os.pipe()
previous = snapshot()
start = last_progress = time.monotonic()
next_scan = start + min(15, stall / 2)
child = subprocess.Popen(sys.argv[3:], stdin=subprocess.DEVNULL, stdout=writer,
                         stderr=writer, start_new_session=True)
os.close(writer)
try:
    while True:
        now = time.monotonic()
        if interrupted:
            sys.exit("MAA 安装已中断。")
        if now - start >= limit:
            sys.exit("MAA 安装超过 4 小时。")
        if now >= next_scan or now - last_progress >= stall:
            current = snapshot()
            if current != previous:
                last_progress = now
            previous = current
            next_scan = now + min(15, stall / 2)
        if now - last_progress >= stall:
            sys.exit("MAA 安装连续 10 分钟无输出且数据和缓存文件无变化。")
        delay = min(1, limit - (now - start), stall - (now - last_progress))
        if reader is None:
            try:
                sys.exit(child.wait(timeout=delay))
            except subprocess.TimeoutExpired:
                continue
        if not select.select([reader], [], [], delay)[0]:
            continue
        try:
            chunk = os.read(reader, 65536)
        except OSError as exc:
            if exc.errno != errno.EIO:  # Linux PTY closed.
                raise
            chunk = b""
        if chunk:
            last_progress = time.monotonic()
            sys.stderr.buffer.write(chunk)
            sys.stderr.buffer.flush()
        else:
            os.close(reader)
            reader = None
finally:
    if child.returncode is None:
        try:
            os.killpg(child.pid, signal.SIGTERM)
            try:
                child.wait(timeout=10)
            except subprocess.TimeoutExpired:
                pass
            os.killpg(child.pid, signal.SIGKILL)  # Also stop any remaining descendants.
        except ProcessLookupError:
            pass
        child.wait()
MONITOR
  watcher=$!
  trap 'kill -TERM "$watcher" 2>/dev/null || :; wait "$watcher" || :; exit 1' INT TERM HUP
  wait "$watcher" || rc=$?
  trap - INT TERM HUP
  return "$rc"
}

# GitHub release asset digests from MaaAssistantArknights/maa-cli v0.7.8.
prepare_cli() {
  local asset="maa_cli-v0.7.8-$cpu-unknown-linux-gnu.tar.gz" checksum
  case $arch in
    amd64) checksum=8ac10686a36bd227cd7b2f2625652cb8bbcf2b9ea001fc88d788030fedb05fbf ;;
    arm64) checksum=7aadb2ee402694c5c9f7ff0d391d546f2e71e02e32f0d545ad4a18df3e4510b4 ;;
  esac
  local url="https://github.com/MaaAssistantArknights/maa-cli/releases/download/v0.7.8/$asset"
  if [[ ! -x /usr/local/bin/maa ]]; then
    echo "下载 maa-cli v0.7.8：$url，核对官方 SHA-256 $checksum，安装至 /usr/local/bin/maa (0755)。"
  fi
  show sudo -u maa-ezgui env HOME=/var/lib/maa-ezgui /usr/local/bin/maa --batch install --force stable --test-time 0
  if ((dry)); then return; fi
  if [[ ! -x /usr/local/bin/maa ]]; then
    temp_dir
    download "$url" "$workspace/$asset" || die 'maa-cli 下载失败，修复网络后可重跑。'
    verify "$checksum" "$workspace/$asset" || die 'maa-cli SHA-256 校验失败'
    unpack "$workspace/$asset" "$workspace/cli"
    [[ -f $workspace/cli/maa ]] || die 'maa-cli 压缩包缺少可执行文件'
    install -D -o root -g root -m 0755 "$workspace/cli/maa" /usr/local/bin/maa
  fi
  if ! install_maa; then
    die 'MAA Core 或资源准备失败。面板已安装，网络恢复后可重跑此脚本。'
  fi
  maa_data_ready || die '未找到完整的 MaaCore 和游戏资源，请核对服务账号的数据目录。'
}
data=/var/lib/maa-ezgui/.local/share/maa
maa_data_ready() {
  [[ -x /usr/local/bin/maa && -s $data/lib/libMaaCore.so &&
     ( -s $data/resource/tasks/tasks.json || -s $data/resource/tasks.json ) ]]
}
if ((prepare_maa)) && [[ ! -x /var/lib/maa-ezgui/maa/current/bin/maa ]]; then
  if ! maa_data_ready; then prepare_cli; fi
  if ((!dry)); then
    (cd /var/lib/maa-ezgui && timeout 15s sudo -u maa-ezgui env HOME=/var/lib/maa-ezgui /usr/local/bin/maa version |
      LC_ALL=C grep -Ei '^[[:space:]]*MaaCore[[:space:]]*:?[[:space:]]*v?[0-9]+([.][0-9]+)+([-+][0-9A-Za-z.-]+)?[[:space:]]*$') ||
      echo '警告：无法读取 MaaCore 版本，将继续安装。请检查运行库（含 libatomic1）和服务账号数据目录，再运行 maa version。' >&2
  fi
fi

# Match the restricted helper's working directory and isolated environment.
compose=(docker compose)
run_compose() (
  cd "$stack"
  exec env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker compose "$@"
)
if ((pull)); then
  show "${compose[@]}" pull redroid
  if ((!dry)); then run_compose pull redroid; fi
fi
if ((start)); then
  show "${compose[@]}" up -d redroid
  confirm '是否立即启动特权 Redroid 容器进行首次设置？'
  if ((!dry)); then run_compose up -d redroid; fi
else
  echo 'Redroid 保持按需启动（restart: "no"）。'
fi

echo '4. 只读检查'
status=0
if ((dry)); then
  show bash deploy/doctor.sh --standalone
  echo '预演完成，未修改系统。'
else
  snapshot || status=1
  for addr in $(hostname -I); do
    if [[ $addr =~ ^[0-9.]+$ ]]; then
      candidate=$(panel_address /etc/maa-ezgui/environment "$addr")
      if [[ $candidate != "$panel" ]]; then echo "面板候选地址（请选择可信局域网）：http://$candidate"; fi
      break
    fi
  done
fi
cat <<NEXT
面板启动后：
  1. 访问 http://$panel 或可信主机地址，设置管理员密码。
  2. 按「总览」中的首次使用引导检查环境，打开虚拟机和投屏。
     保持 ADB 绑定到 127.0.0.1:5555，投屏上游绑定到 127.0.0.1:8000。
  3. 安装可信来源的明日方舟 APK，登录后测试一次 MAA 任务。
  4. 在「任务与排程」应用生效序列，面板会自动按时运行。
NEXT
echo '排障与 Issue 报告脱敏说明：docs/TROUBLESHOOTING.md'
exit "$status"

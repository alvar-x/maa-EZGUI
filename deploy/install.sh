#!/usr/bin/env bash
# Initial installation on a Linux systemd host. Use deploy.sh for live upgrades.
set -euo pipefail
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
umask 022
src=$(cd -- "$(dirname -- "${BASH_SOURCE[0]:-$0}")" && pwd -P)
root=/opt/maa-ezgui
compose=/srv/stacks/redroid
binary=''
version=''
dry=0
build=1
check_devices=0 prepare_binder=0
doctor=1
die() { printf 'Install aborted: %s\n' "$1" >&2; exit 1; }
usage() {
  cat <<'USAGE'
Usage: deploy/install.sh [options]
  --dry-run                 Show preflight and plan without root or writes
  --binary PATH             Executable (default ./dist/maa-ezgui if present)
  --version VER             Release name (default derived from binary checksum)
  --compose-dir DIR         Must match the helper's /srv/stacks/redroid
  --skip-build-ws-scrcpy    Skip the optional local screen image build
  --check-devices           Check mount sources before a requested device start
  --prepare-binder          Set up native Linux Binder (bootstrap only, outside CTs)
  --skip-doctor             Skip diagnostics, keep mandatory safety checks
  --help                    Show this help
USAGE
}
while (($#)); do
  case $1 in
    --help|-h) usage; exit 0 ;;
    --dry-run) dry=1 ;;
    --skip-build-ws-scrcpy) build=0 ;;
    --enable-timer) echo 'Deprecated: --enable-timer is ignored. The panel schedules applied sequences automatically.' >&2 ;;
    --check-devices) check_devices=1 ;;
    --prepare-binder) prepare_binder=1; check_devices=1 ;;
    --skip-doctor) doctor=0 ;;
    --binary|--version|--compose-dir)
      (($# >= 2)) && [[ -n $2 ]] || die 'Missing option value.'
      case $1 in
        --binary) binary=$2 ;;
        --version) version=$2 ;;
        --compose-dir) compose=$2 ;;
      esac
      shift ;;
    *) usage >&2; exit 2 ;;
  esac
  shift
done
[[ $compose == /srv/stacks/redroid ]] || die 'The restricted Docker helper pins /srv/stacks/redroid. Custom Compose directories are unsupported.'
[[ -z $version || $version =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]] || die 'Invalid release name.'
((dry || EUID == 0)) || die 'Run as root or use --dry-run.'
if [[ -z $binary && -f ./dist/maa-ezgui ]]; then binary=./dist/maa-ezgui; fi
if [[ -n $binary ]]; then
  [[ -f $binary && -x $binary ]] || die 'Provide an executable regular file with --binary.'
  if [[ -z $version ]]; then
    digest=$(sha256sum < "$binary")
    version="build-${digest:0:16}"
  fi
fi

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
preflight() {
  ((doctor)) || return 0
  echo 'Read-only preflight'
  # Use the shipped checks even if an older binary is present. Never run a
  # caller-supplied MAA_EZGUI_MAA_BIN or contact a configured remote endpoint.
  if ! env -i PATH="$PATH" bash "$src/doctor.sh" --standalone --compose-dir "$compose" --listen "$panel"; then
    if ((!dry)); then die 'Resolve failed preflight checks before installing.'; fi
    echo 'Warning: resolve failed checks before installation.'
  fi
}
if ((dry)); then
  preflight
  echo 'Dry run only. No files or services will be changed.'
  echo 'Check Docker Engine, Compose, adb, systemd, visudo and trusted paths.'
  echo 'Ensure the maa-ezgui system user and group exist without docker membership.'
  echo 'Prepare root-owned releases, helpers and Compose directories (0755), state and configuration directories (0750).'
  echo 'Install reference stack under /srv/stacks/redroid, preserving custom Compose and service configuration.'
  if [[ ! -d /dev/dri ]]; then echo 'Reference stack only: set REDROID_GPU_MODE=guest and remove the /dev/dri mount.'; fi
  if [[ $(uname -m) == aarch64 ]]; then echo 'ARM64 experimental: use native Redroid 13 and remove x86 ABI overrides on the reference stack.'; fi
  echo 'Record root-only installation backups under /opt/maa-ezgui/install-state.'
  echo 'Validate sudoers, install restricted Docker and panel update helpers (0755), sudoers (0440) and maa-ezgui.service, then reload systemd.'
  if ((build)); then echo 'Build the reference ws-scrcpy image if missing.'; fi
  if [[ -n $binary ]]; then echo 'Install immutable binary release and atomically switch current.'
  elif [[ ! -x $root/current/maa-ezgui ]]; then echo 'No binary found. Stage files only and leave services disabled.'; exit 0; fi
  echo "Link /usr/local/bin/maa-ezgui, enable and start maa-ezgui.service and check http://$panel/health/ready."
  exit 0
fi

for tool in python3 adb curl systemctl sha256sum sudo visudo getent groupadd useradd nologin flock; do
  command -v "$tool" >/dev/null || die "Missing required tool: $tool"
done
if ! PATH=/usr/bin:/bin command -v systemd-run >/dev/null; then
  echo '警告：未找到 systemd-run，面板自更新不可用，继续安装。' >&2
fi
[[ -x /usr/bin/docker && -x /usr/bin/sudo ]] || die 'The helper requires /usr/bin/docker and /usr/bin/sudo.'
local_docker() { env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker "$@"; }
local_docker compose version >/dev/null 2>&1 || die 'Install the Docker Compose plugin.'
local_docker info --format '{{.ServerVersion}}' >/dev/null 2>&1 || die 'Local Docker daemon unavailable.'
systemctl show --property=Version >/dev/null 2>&1 || die 'A running systemd manager is required.'
visudo -cf "$src/sudoers.d-maa-ezgui" >/dev/null || die 'Invalid sudoers rule.'

# Keep the recorder and its allowlist with the corresponding rollback reader.
source "$src/bootstrap-rollback.sh"
tracked_install() (
  local mode=$1 from=$2 dest=$3 tmp
  tmp=$(mktemp "${dest%/*}/.maa-ezgui.XXXXXXXX")
  trap 'rm -f -- "$tmp"' EXIT
  install -o root -g root -m "$mode" -- "$from" "$tmp"
  install_ledger replace "$dest" "$tmp"
)

# Reject symlinks and writable inputs along every privileged path. Do not
# silently promote an existing untrusted file or directory to root ownership.
trusted() {
  local path=$1 perm
  [[ ! -L $path ]] || die "Refusing symlink at $path"
  [[ -e $path ]] || return 0
  [[ $(stat -c %u -- "$path") == 0 ]] || die "Expected root ownership at $path"
  perm=$(stat -c %a -- "$path")
  (( (8#$perm & 8#022) == 0 )) || die "Group/world-writable path: $path"
}
normalize_managed() {
  local path=$1 mode=$2 tmp
  trusted "$path"
  [[ -e $path ]] || return 0
  [[ -f $path ]] || die "Expected regular file at $path"
  [[ $(stat -c %g:%a -- "$path") != "0:$mode" ]] || return 0
  # Replace this directory entry only, even if the old file has hard links.
  tmp=$(mktemp "${path%/*}/.maa-ezgui.XXXXXXXX")
  if ! install -o root -g root -m "$mode" -- "$path" "$tmp" || ! install_ledger replace "$path" "$tmp"; then
    rm -f -- "$tmp"
    die "无法修正文件权限：$path"
  fi
}
units=(maa-ezgui.service)
for path in /usr /usr/local /usr/local/bin /opt "$root" "$root"/{helpers,helpers/docker,helpers/panel-update,releases,deploy.lock} /srv /srv/stacks "$compose" \
  "$compose"/{data,docker-compose.yml,Dockerfile.ws-scrcpy,.env,.env.example} \
  /etc/maa-ezgui /etc/maa-ezgui/environment /etc/sudoers.d /etc/sudoers.d/maa-ezgui \
  /etc/systemd/system "${units[@]/#//etc/systemd/system/}"; do
  trusted "$path"
done
check_cli() {
  trusted "$1"
  [[ -f $1 ]] || die "Expected regular file at $1"
  trusted "$root/backups"
  [[ ! -e $root/backups || -d $root/backups ]] || die "Expected directory at $root/backups"
}
if [[ -e /usr/local/bin/maa-ezgui && ! -L /usr/local/bin/maa-ezgui ]]; then
  check_cli /usr/local/bin/maa-ezgui
fi
for path in "$compose"/{compose,docker-compose}{,.override}.{yaml,yml}; do
  if [[ $path != "$compose/docker-compose.yml" && ( -e $path || -L $path ) ]]; then
    die 'Remove competing Compose files and overrides before installing the reference stack.'
  fi
done
[[ ! -L /var/lib/maa-ezgui ]] || die 'Refusing symlink for service state.'
check_account() {
  local memberships
  memberships=$(id -Gn maa-ezgui) || die 'Cannot verify service account.'
  [[ " $memberships " != *' docker '* ]] || die 'Remove maa-ezgui from the docker group first.'
  [[ $(id -u maa-ezgui) != 0 && $(id -gn maa-ezgui) == maa-ezgui ]] || die 'Unsafe service UID or primary group.'
}
if getent passwd maa-ezgui >/dev/null; then check_account; fi
install -d -o root -g root -m 0755 "$root" "$root/releases" "$root/helpers"
exec 9>"$root/deploy.lock"
flock -n 9 || die 'Another installation or deployment is running.'
if [[ -e $root/current || -L $root/current ]]; then
  old=$(readlink "$root/current") || die 'Expected a current release symlink.'
  [[ $old =~ ^releases/[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]] || die 'Unsafe current release target.'
  trusted "$root/$old"
  trusted "$root/$old/maa-ezgui"
  [[ -x $root/current/maa-ezgui ]] || die 'Broken current release.'
  if [[ -n $binary && $old != "releases/$version" ]] && systemctl is-active --quiet maa-ezgui.service; then
    die 'Use deploy.sh to upgrade a running panel safely.'
  fi
fi
if [[ -n $binary ]]; then
  release=$root/releases/$version
  trusted "$release"
  trusted "$release/maa-ezgui"
  if [[ -e $release ]]; then
    [[ -x $release/maa-ezgui ]] && cmp -s -- "$binary" "$release/maa-ezgui" || die 'Release exists with different contents. Choose a new --version.'
  fi
fi

install_ledger begin
if ((prepare_binder)); then
  if systemd-detect-virt --container --quiet || [[ -e /run/systemd/container || -e /.dockerenv ]]; then
    die '容器内禁止配置 Binder'
  fi
  [[ -f $src/binder.py ]] || die '缺少 binder.py，请使用配套发布包。'
  trusted /usr/local/lib
  trusted /usr/local/lib/maa-ezgui
  install -d -m 0755 /usr/local/lib/maa-ezgui
  tracked_install 0644 "$src/binder.py" /usr/local/lib/maa-ezgui/binder.py
  tracked_install 0644 /dev/stdin /etc/systemd/system/maa-ezgui-binder.service <<'UNIT'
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
if ((check_devices)); then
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

normalize_managed "$root/helpers/docker" 755
normalize_managed "$root/helpers/panel-update" 755
normalize_managed /etc/sudoers.d/maa-ezgui 440
for unit in "${units[@]}"; do normalize_managed "/etc/systemd/system/$unit" 644; done
preflight

getent group maa-ezgui >/dev/null || groupadd --system maa-ezgui
if ! getent passwd maa-ezgui >/dev/null; then
  useradd --system --gid maa-ezgui --home-dir /var/lib/maa-ezgui --no-create-home --shell "$(command -v nologin)" maa-ezgui
fi
check_account
install -d -o maa-ezgui -g maa-ezgui -m 0750 /var/lib/maa-ezgui
install -d -o root -g maa-ezgui -m 0750 /etc/maa-ezgui
install -d -o root -g root -m 0755 "$compose" "$compose/data"
for file in docker-compose.yml Dockerfile.ws-scrcpy .env.example; do
  if [[ ! -e $compose/$file ]]; then tracked_install 0644 "$src/$file" "$compose/$file"; fi
done
if [[ ! -e $compose/.env ]]; then tracked_install 0644 "$src/.env.example" "$compose/.env"; fi
# Only adapt the reference file, under the installation lock and after trusted-path checks.
stack_file=$compose/docker-compose.yml
settings=$compose/.env
if cmp -s -- "$src/docker-compose.yml" "$stack_file"; then
  # Adapt copies so even an interrupted sed never leaves an unrecorded target.
  (
    stage=$(mktemp -d "$compose/.maa-ezgui.XXXXXXXX")
    trap 'rm -f -- "$stage/docker-compose.yml" "$stage/.env"; rmdir -- "$stage"' EXIT
    cp -p -- "$stack_file" "$settings" "$stage/"
    stack_file=$stage/docker-compose.yml
    settings=$stage/.env
    if [[ ! -d /dev/dri ]]; then
      echo '未检测到 /dev/dri，参考栈自动使用软件渲染。'
      sed -i -E '/^[[:space:]]*(export[[:space:]]+)?REDROID_GPU_MODE[[:space:]]*=/d' "$settings"
      printf '\nREDROID_GPU_MODE=guest\n' >> "$settings"
      sed -i '\|^      - /dev/dri:/dev/dri$|d' "$stack_file"
    fi
    if [[ $(uname -m) == aarch64 ]]; then
      echo 'ARM64 实验支持：为参考栈选择原生 Redroid 13，移除 x86 ABI 覆盖。'
      sed -i 's|^REDROID_IMAGE=erstt/redroid:13.0.0_ndk_ChromeOS$|REDROID_IMAGE=redroid/redroid:13.0.0-latest|' "$settings"
      sed -i '/^      - ro\.product\.cpu\.abilist/d' "$stack_file"
    fi
    for node in binder hwbinder vndbinder; do
      if [[ ! -c /dev/binderfs/$node && -c /dev/$node ]]; then
        sed -i "s|/dev/binderfs/$node:|/dev/$node:|" "$stack_file"
      fi
    done
    install_ledger replace "$compose/docker-compose.yml" "$stack_file"
    install_ledger replace "$compose/.env" "$settings"
  )
else
  echo '保留现有自定义 Compose 和环境设置。无 GPU 时请确认 guest 模式和 DRI 挂载，ARM64 请核对镜像和 ABI。'
fi
# Render exactly the stack used by the helper, without overriding its file selection.
if grep -Eq '^[[:space:]]*(export[[:space:]]+)?COMPOSE_FILE[[:space:]]*=' "$settings"; then
  die 'Remove COMPOSE_FILE from the stack environment.'
fi
(cd "$compose" && local_docker compose --profile web config --format json) | python3 -I -B -c '
import json, os, stat, sys
services = json.load(sys.stdin)["services"]
for name, port in (("redroid", 5555), ("ws-scrcpy", 8000)):
    service = services[name]
    ports = service.get("ports", [])
    if (len(ports) != 1 or ports[0].get("host_ip") != "127.0.0.1"
            or ports[0].get("target") != port or str(ports[0].get("published")) != str(port)
            or service.get("restart", "no") != "no" or service.get("network_mode") == "host"):
        sys.exit(f"Require {name} on 127.0.0.1:{port} only and restart policy no.")
if sys.argv[1] == "1":
    device = services["redroid"]
    if os.uname().machine == "aarch64" and any(
            arg.startswith("ro.product.cpu.abilist") for arg in device.get("command", [])):
        sys.exit("Apply the ARM64 changes above before starting Redroid.")
    mounts = {v["target"]: v.get("source") for v in device.get("volumes", [])}
    for node in ("binder", "hwbinder", "vndbinder"):
        src = mounts.get("/dev/" + node)
        if not src or not os.path.exists(src) or not stat.S_ISCHR(os.stat(src).st_mode):
            sys.exit("Check Compose mount source for " + node)
    if not os.path.isdir("/dev/dri") and ("/dev/dri" in mounts or
            "androidboot.redroid_gpu_mode=guest" not in device.get("command", [])):
        sys.exit("Apply the guest GPU changes above before starting Redroid.")
' "$check_devices" || die 'Check the stack, device mounts and loopback ports before installation.'

if [[ ! -e /etc/maa-ezgui/environment ]]; then
  install -o root -g maa-ezgui -m 0640 /dev/stdin /etc/maa-ezgui/environment <<'ENV'
# MAA_EZGUI_LISTEN=127.0.0.1:8088
# MAA_EZGUI_MAA_BIN=/usr/local/bin/maa
# MAA_EZGUI_MAA_MANIFEST=
# MAA_EZGUI_APK_MANIFEST=
# MAA_EZGUI_APK_CERT_SHA256=
ENV
fi
tracked_install 0755 "$src/maa-ezgui-docker-helper.sh" "$root/helpers/docker"
tracked_install 0755 "$src/maa-ezgui-panel-update-helper.sh" "$root/helpers/panel-update"
tracked_install 0440 "$src/sudoers.d-maa-ezgui" /etc/sudoers.d/maa-ezgui
for unit in "${units[@]}"; do tracked_install 0644 "$src/$unit" "/etc/systemd/system/$unit"; done
systemctl daemon-reload
if ((build)) && ! local_docker image inspect maa-ezgui-ws-scrcpy:1.19-ws8 >/dev/null 2>&1; then
  # The Dockerfile needs no local files. Keep Android data and .env out of the build context.
  local_docker build -t maa-ezgui-ws-scrcpy:1.19-ws8 - < "$compose/Dockerfile.ws-scrcpy"
fi
if [[ -n $binary ]]; then
  if [[ ! -d $release ]]; then
    staging=$(mktemp -d "$root/releases/.install.XXXXXXXX")
    trap 'rm -f -- "$staging/maa-ezgui"; rmdir -- "$staging" 2>/dev/null || true' EXIT
    chmod 0755 "$staging"
    install -o root -g root -m 0755 -- "$binary" "$staging/maa-ezgui"
    mv -T -- "$staging" "$release"
    trap - EXIT
  fi
  ln -sfnT "releases/$version" "$root/current.new"
  install_ledger replace "$root/current" "$root/current.new"
fi
if [[ ! -x $root/current/maa-ezgui ]]; then
  echo 'Files staged. Re-run with --binary to enable the panel.'
  exit 0
fi
if [[ ! -d /usr/local/bin ]]; then install -d -o root -g root -m 0755 /usr/local/bin; fi
cli=/usr/local/bin/maa-ezgui
if [[ -e $cli && ! -L $cli ]]; then
  check_cli "$cli"
  [[ -d $root/backups ]] || mkdir -m 0700 -- "$root/backups"
  backup=$(mktemp "$root/backups/maa-ezgui.XXXXXXXX")
  cp -p -- "$cli" "$backup"
  echo "已备份原有命令至 $backup"
fi
link_dir=$(mktemp -d /usr/local/bin/.maa-ezgui.XXXXXXXX)
trap 'rm -f -- "$link_dir/cli"; rmdir -- "$link_dir"' EXIT
ln -s "$root/current/maa-ezgui" "$link_dir/cli"
chown -h root:root "$link_dir/cli"
install_ledger replace "$cli" "$link_dir/cli"
rmdir -- "$link_dir"
trap - EXIT
systemctl enable --now maa-ezgui.service
ready=0
for _ in {1..20}; do
  if [[ $(curl -q --noproxy '*' -s --max-time 2 -o /dev/null -w '%{http_code}' "http://$panel/health/ready") == 200 ]]; then ready=1; break; fi
  sleep 1
done
((ready)) || die 'Panel readiness failed. Inspect maa-ezgui.service.'
echo 'Panel ready. Keep ADB and screen ports on loopback.'

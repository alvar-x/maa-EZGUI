#!/usr/bin/env bash
# Read-only pre-install checks. Never source .env, connect adb, invoke sudo,
# start containers, or forward diagnostic command output to the report.
set -uo pipefail
standalone=0
for arg in "$@"; do [[ $arg == --standalone ]] && standalone=1; done
if (( ! standalone )); then
  for bin in /opt/maa-ezgui/current/maa-ezgui ./dist/maa-ezgui; do
    if [[ -f $bin && -x $bin ]]; then
      if (( EUID == 0 )) && [[ $bin == /opt/maa-ezgui/current/maa-ezgui ]]; then
        exec runuser -u maa-ezgui -- "$bin" doctor "$@"
      fi
      exec "$bin" doctor "$@"
    fi
  done
  if command -v maa-ezgui >/dev/null; then exec maa-ezgui doctor "$@"; fi
fi

format=text
data=${MAA_EZGUI_DATA_DIR:-/var/lib/maa-ezgui}
compose=${MAA_EZGUI_COMPOSE_DIR:-/srv/stacks/redroid}
maa=${MAA_EZGUI_MAA_BIN:-/usr/local/bin/maa}
panel=${MAA_EZGUI_LISTEN:-0.0.0.0:8088}
adb_addr=${MAA_EZGUI_ADB_ADDR:-127.0.0.1:5555}
screen=${MAA_EZGUI_SCREEN_UPSTREAM:-http://127.0.0.1:8000}
usage() { echo 'Usage: doctor.sh [--standalone] [--markdown | --format text|markdown] [--listen addr] [--adb addr] [--screen-upstream url] [--compose-dir dir] [--data-dir dir] [--maa-bin path]'; }
while (($#)); do
  case $1 in
    --standalone) ;;
    --markdown) format=markdown ;;
    -h|--help) usage; exit 0 ;;
    --format|--data-dir|--compose-dir|--maa-bin|--listen|--adb|--screen-upstream)
      (($# >= 2)) || { usage >&2; exit 2; }
      case $1 in
        --format) format=$2 ;;
        --data-dir) data=$2 ;;
        --compose-dir) compose=$2 ;;
        --maa-bin) maa=$2 ;;
        --listen) panel=$2 ;;
        --adb) adb_addr=$2 ;;
        --screen-upstream) screen=$2 ;;
      esac
      shift ;;
    *) usage >&2; exit 2 ;;
  esac
  shift
done
[[ $format == text || $format == markdown ]] || { usage >&2; exit 2; }

export LC_ALL=C
failed=0
result() {
  if [[ $1 == fail ]]; then failed=1; fi
  printf '  %-4s  %s: %s\n' "$1" "$2" "$3"
}
probe() {
  env -i PATH="$PATH" LC_ALL=C HOME=/proc/self DOCKER_CONFIG=/proc/self timeout -k 1 3 "$@" 2>/dev/null
}
version() {
  local id=$1 severity=$2 hint=$3 output suffix=''
  shift 3
  if output=$(probe "$@"); then
    if [[ $output =~ ^((Docker(\ Compose)?|Android\ Debug\ Bridge|maa(-cli)?)\ )?(version\ )?v?([0-9]{1,3}\.[0-9]{1,3}(\.[0-9]{1,4})?)([[:space:],+-]|$) ]]; then
      suffix=" (${BASH_REMATCH[6]})"
    fi
    result pass "$id" "Version command succeeded$suffix"
  else
    result "$severity" "$id" "$hint"
  fi
}

if [[ $format == markdown ]]; then printf '### maa-ezgui doctor\n\n```text\n'; fi
echo '[Host]'
case $(uname -sm 2>/dev/null) in
  'Linux x86_64') result pass platform linux/amd64 ;;
  'Linux aarch64') result pass platform linux/arm64 ;;
  *) result fail platform 'Expected Linux amd64 or arm64' ;;
esac
if [[ $(uname -r 2>/dev/null) =~ ^[0-9]{1,3}\.[0-9]{1,3}(\.[0-9]{1,4})? ]]; then
  result pass kernel "Linux ${BASH_REMATCH[0]}"
else result warn kernel 'Kernel release unavailable'; fi
virt=$(probe systemd-detect-virt)
if [[ $virt == lxc ]] || grep -qs lxc /run/systemd/container /proc/1/cgroup; then
  result pass virtualization 'LXC detected, check device passthrough'
elif [[ $virt == none ]]; then result pass virtualization 'No virtualization detected'
elif [[ -n $virt ]]; then result pass virtualization 'Virtual machine or container detected'
else result warn virtualization 'Virtualization unknown'; fi
if [[ -d /dev/dri ]]; then result pass gpu 'DRI present for host GPU mode'
else result warn gpu 'No DRI. Use guest GPU mode and remove the DRI mount.'; fi

echo '[BinderFS and memfd]'
if grep -qsw binder /proc/filesystems; then result pass binderfs 'BinderFS supported'
else result warn binderfs 'Check binder_linux or legacy binder devices.'; fi
for device in binder hwbinder vndbinder; do
  if [[ -c /dev/binderfs/$device ]]; then result pass "$device" 'BinderFS device present'
  elif [[ -c /dev/$device ]]; then result pass "$device" 'Use the legacy device as the Compose mount source.'
  else result fail "$device" 'Missing. Load binder_linux and provision all three binderfs devices on the host.'; fi
done
if probe python3 -I -B -c 'import os; os.close(os.memfd_create("maa-check"))'; then
  result pass memfd 'memfd support detected'
else result warn memfd 'Check Python 3, CONFIG_MEMFD_CREATE and container permissions.'; fi

echo '[Docker and Compose]'
docker_cli=docker
if [[ $(command -v docker) == /opt/maa-ezgui/helpers/docker ]]; then docker_cli=/usr/bin/docker; fi
version docker fail 'Install Docker Engine.' "$docker_cli" --version
version docker.compose fail 'Install the Docker Compose plugin.' "$docker_cli" compose version
if [[ -f $compose/docker-compose.yml ]]; then result pass compose.file 'Compose file present'
else result warn compose.file 'Install the reference Compose stack.'; fi
if probe "$docker_cli" info --format '{{.ServerVersion}}' >/dev/null; then
  result pass docker.daemon 'Local daemon reachable'
  redroid_image=erstt/redroid:13.0.0_ndk_ChromeOS
  if [[ -f $compose/.env && -r $compose/.env ]]; then
    while IFS= read -r line || [[ -n $line ]]; do
      if [[ $line =~ ^[[:space:]]*(export[[:space:]]+)?REDROID_IMAGE[[:space:]]*=[[:space:]]*[\"\']?([A-Za-z0-9][A-Za-z0-9._/:@-]*)[\"\']?[[:space:]]*(#.*)?$ ]]; then
        redroid_image=${BASH_REMATCH[2]}
      fi
    done < "$compose/.env"
  fi
  for service in redroid ws-scrcpy; do
    image=$redroid_image
    [[ $service == ws-scrcpy ]] && image=maa-ezgui-ws-scrcpy:1.19-ws8
    if probe "$docker_cli" image inspect --format '{{.Id}}' -- "$image" >/dev/null; then result pass "$service.image" 'Reference image present'
    else result warn "$service.image" 'Reference image unavailable. Custom tags may differ.'; fi
    if probe "$docker_cli" container inspect --format '{{.Id}}' "$service" >/dev/null; then result pass "$service.container" 'Container present'
    else result warn "$service.container" 'Absent. Normal before on-demand startup or after shutdown.'; fi
  done
else
  result warn docker.daemon 'Local daemon inaccessible. The service uses /opt/maa-ezgui/helpers/docker and must stay outside the docker group.'
fi

echo '[Android tools]'
version adb fail 'Install Android platform tools.' adb version
for tool in aapt apksigner; do
  if command -v "$tool" >/dev/null; then result pass "$tool" 'Available'
  else result warn "$tool" 'Only required for verified Bilibili APK auto-update with MAA_EZGUI_APK_CERT_SHA256.'; fi
done
echo '[MAA CLI and bundle]'
version maa.cli warn 'Check the system maa-cli installation or configure a managed bundle.' "$maa" --version
current=$data/maa/current
if [[ ! -L $current ]]; then result warn maa.bundle 'Managed link unavailable. A system CLI can be used instead.'
elif [[ -f $current/bin/maa && -x $current/bin/maa ]]; then
  target=$(readlink -- "$current" 2>/dev/null)
  [[ $target =~ ^releases/v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,4}$ ]] || target='target redacted'
  result pass maa.bundle "Managed executable present ($target)"
else result fail maa.bundle 'Managed link has no executable.'; fi

echo '[Disk space]'
disk() {
  local path=$2 stats bytes status=pass
  while [[ ! -e $path && $path != / && $path != . ]]; do path=$(dirname -- "$path" 2>/dev/null) || break; done
  stats=$(stat -f -c '%a:%S' -- "$path" 2>/dev/null)
  if [[ $stats =~ ^([0-9]+):([0-9]+)$ ]]; then
    bytes=$(( BASH_REMATCH[1] * BASH_REMATCH[2] ))
    if ((bytes < 1610612736)); then status=fail; elif ((bytes < 5368709120)); then status=warn; fi
    result "$status" "disk.$1" "$((bytes/1048576)) MiB available (5 GiB recommended)"
  else result warn "disk.$1" 'Free space unavailable'; fi
}
disk data "$data"
disk compose "$compose"

echo '[Ports and health]'
tables=()
for table in /proc/net/tcp /proc/net/tcp6; do
  if [[ -r $table ]]; then tables+=("$table"); else result warn listeners 'Listener inspection incomplete'; fi
done
port_check() {
  local id=$1 addr=$2 host port hex listener='' up=0 path http_host
  if [[ $addr =~ ^(\[([0-9a-fA-F:]+)\]|[a-zA-Z0-9._-]*):([0-9]{1,5})$ ]]; then
    host=${BASH_REMATCH[2]:-${BASH_REMATCH[1]}}
    port=$((10#${BASH_REMATCH[3]}))
  else result warn "port.$id" 'Invalid endpoint'; return; fi
  if ((port == 0 || port > 65535)); then result warn "port.$id" 'Invalid port'; return; fi
  case $host in ''|0.0.0.0) host=127.0.0.1 ;; ::) host=::1 ;; esac
  printf -v hex '%04X' "$port"
  if ((${#tables[@]})); then
    listener=$(awk -v port="$hex" '$4=="0A" {split($2,a,":"); if(a[2]==port){seen=1; if(a[1]~/^0+$/)wild=1}} END {if(wild)print "wildcard";else if(seen)print "listening"}' "${tables[@]}" 2>/dev/null)
  fi
  if probe bash -c 'exec 3<>"/dev/tcp/$1/$2"' _ "$host" "$port"; then up=1; fi
  if [[ $id != panel && $listener == wildcard ]]; then result warn "port.$id" "TCP $port wildcard listener. Bind to loopback only."
  elif ((up)); then result pass "port.$id" "TCP $port reachable"
  elif [[ $id == panel ]]; then result warn port.panel "TCP $port unreachable. Normal before installation."
  else result warn "port.$id" "TCP $port unreachable. Normal while the on-demand device is asleep."; fi
  if [[ $id == panel && $up == 1 ]]; then
    http_host=$host
    [[ $host == *:* ]] && http_host="[$host]"
    for path in live ready; do
      if [[ $(probe curl -q --noproxy '*' -s --max-time 2 -o /dev/null -w '%{http_code}' "http://$http_host:$port/health/$path") == 200 ]]; then
        result pass "health.$path" 'HTTP 200'
      else result fail "health.$path" 'Check panel health, port conflicts and curl.'; fi
    done
  fi
}
port_check panel "$panel"
port_check adb "$adb_addr"
authority=${screen#*://}
authority=${authority%%[/?#]*}
authority=${authority##*@}
if [[ $authority != *:* || $authority == *']' ]]; then
  case $screen in https:*|wss:*) authority+=:443 ;; *) authority+=:80 ;; esac
fi
port_check screen "$authority"

echo '[Permissions and systemd]'
if groups=$(probe id -Gn maa-ezgui); then
  if [[ " $groups " == *' docker '* ]]; then result fail service.user 'Remove the service account from the docker group.'
  else result pass service.user 'Service account outside docker group'; fi
else result warn service.user 'Service account unavailable. Run the installer.'; fi
permissions() {
  local attrs
  if ! attrs=$(stat -c '%u:%g:%a' -- "$2" 2>/dev/null); then result warn "$1" 'Missing or inaccessible. Check as administrator.'
  elif [[ -f $2 && ! -L $2 && $attrs == "0:0:$3" ]]; then result pass "$1" 'Ownership and mode correct'
  else result fail "$1" "Require root:root 0$3 and a regular file."; fi
}
permissions helper /opt/maa-ezgui/helpers/docker 755
permissions helper.panel-update /opt/maa-ezgui/helpers/panel-update 755
permissions sudoers /etc/sudoers.d/maa-ezgui 440
if command -v systemctl >/dev/null; then
  if probe systemctl is-active --quiet maa-ezgui.service >/dev/null; then result pass maa-ezgui.service Active
  else result warn maa-ezgui.service 'Inactive or unavailable'; fi
else result warn systemd 'systemctl unavailable'; fi
if [[ $format == markdown ]]; then printf '```\n'; fi
exit "$failed"

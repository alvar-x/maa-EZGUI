#!/bin/bash
set -euo pipefail
action=${1:-deploy}
[[ $action == deploy || $action == rollback ]] || exit 64
version=${VERSION:-$(date -u +%Y%m%dT%H%M%S%N)}
[[ $version =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || exit 64
binary=${BINARY:-${BIN:-dist/maa-ezgui}}
if [[ -n ${LOCAL_STAGING_DIR:-} ]]; then
  root=$(realpath -m -- "$LOCAL_STAGING_DIR")
  [[ "$root" != / && "$root" != /opt/maa-ezgui ]] || exit 64
  local_only=1
elif [[ ${CONFIRM_DEPLOY:-} == 1 && ${ON_TARGET:-} == 1 ]]; then
  root=/opt/maa-ezgui
  local_only=0
  # Both the privileged helper and its Compose inputs must be trusted.
  for p in "$root" "$root/helpers" "$root/helpers/docker" \
           /srv/stacks/redroid /srv/stacks/redroid/docker-compose.yml /srv/stacks/redroid/.env; do
    [[ ! -L "$p" ]] || { echo "Refusing symlink: $p" >&2; exit 66; }
    if [[ -e "$p" ]]; then
      [[ "$(stat -c '%u' "$p")" == 0 ]] || { echo "Refusing non-root owned path: $p" >&2; exit 66; }
      perm=$(stat -c '%a' "$p")
      (( (8#$perm & 8#022) == 0 )) || { echo "Refusing group/world-writable path: $p ($perm)" >&2; exit 66; }
    fi
  done
else
  [[ ${CONFIRM_DEPLOY:-} == 1 && ${HOST:-} =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.@-]*$ ]] || { echo 'Requires LOCAL_STAGING_DIR or HOST and CONFIRM_DEPLOY=1' >&2; exit 64; }
  if [[ $action == deploy ]]; then
    (cd dist && sha256sum -c maa-ezgui.sha256)
    ssh -- "$HOST" "mkdir -p /opt/maa-ezgui/incoming && mkdir /opt/maa-ezgui/incoming/$version"
    scp -- dist/{maa-ezgui,maa-ezgui.sha256,manifest.json} "$HOST:/opt/maa-ezgui/incoming/$version/"
  fi
  exec ssh -- "$HOST" "CONFIRM_DEPLOY=1 ON_TARGET=1 VERSION=$version bash -s -- $action" < "$0"
fi
mkdir -p "$root/releases"
exec 9>"$root/deploy.lock"
flock -n 9
old=$(readlink "$root/current" || true)
valid_target() { [[ $1 =~ ^releases/[A-Za-z0-9][A-Za-z0-9._-]*$ && -x "$root/$1/maa-ezgui" ]]; }
if [[ -n "$old" ]]; then valid_target "$old" || exit 65; fi
if [[ $action == rollback ]]; then
  target=$(readlink "$root/previous")
  valid_target "$target" || exit 65
else
  target="releases/$version"
  if (( ! local_only )); then
    cd "$root/incoming/$version"
    sha256sum -c maa-ezgui.sha256
    case $(uname -m) in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) exit 65 ;; esac
    grep -Fq "\"arch\":\"$arch\"" manifest.json
    binary=./maa-ezgui
  fi
  mkdir "$root/$target"
  install -m 0755 "$binary" "$root/$target/maa-ezgui"
  cmp -- "$binary" "$root/$target/maa-ezgui"
  if (( ! local_only )); then install -m 0644 manifest.json maa-ezgui.sha256 "$root/$target/"; fi
fi
switch_link(){
  ln -sfnT "$1" "$root/$2.new"
  mv -Tf "$root/$2.new" "$root/$2"
  sync -f "$root"
}
if (( ! local_only )) && [[ -n "$old" ]]; then
  runuser -u maa-ezgui -- "$root/$old/maa-ezgui" drain --wait-idle
  trap 'runuser -u maa-ezgui -- "$root/$old/maa-ezgui" drain --resume || true' EXIT
  runuser -u maa-ezgui -- "$root/$old/maa-ezgui" backup --dest "/var/lib/maa-ezgui/backups/panel-$(date +%s%N).db"
fi
health(){
  if (( local_only )); then
    [[ ${SIMULATE_HEALTH_FAILURE:-${SIMULATE_HEALTH_FAIL:-0}} != 1 && ${HEALTH_CHECK_FAIL:-0} != 1 ]] || return 1
    [[ -x "$root/current/maa-ezgui" ]]
    return
  fi
  systemctl restart maa-ezgui || return 1
  for _ in {1..20}; do
    if curl -q --noproxy '*' -fsS --max-time 2 http://127.0.0.1:8088/health/live >/dev/null &&
       curl -q --noproxy '*' -fsS --max-time 2 http://127.0.0.1:8088/health/ready >/dev/null; then return 0; fi
    sleep 1
  done
  return 1
}
switch_link "$target" current
if ! health; then
  echo 'Health check failed, rolling back' >&2
  if [[ -n "$old" ]]; then
    switch_link "$old" current
    if (( ! local_only )); then systemctl restart maa-ezgui; fi
  else
    rm -f "$root/current"
    if (( ! local_only )); then systemctl stop maa-ezgui; fi
  fi
  exit 1
fi
if [[ -n "$old" ]]; then switch_link "$old" previous; fi

# Retire only the former panel trigger after a healthy upgrade. Keep its
# files for inspection and let an in-flight oneshot finish normally.
if (( ! local_only )) && [[ $action == deploy && -f /etc/systemd/system/maa-ezgui-enqueue.timer && ! -L /etc/systemd/system/maa-ezgui-enqueue.timer ]]; then
  systemctl disable --now maa-ezgui-enqueue.timer || echo 'Warning: panel upgraded, but the obsolete maa-ezgui-enqueue.timer needs administrator cleanup.' >&2
fi

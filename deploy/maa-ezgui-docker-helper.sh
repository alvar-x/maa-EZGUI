#!/bin/bash
set -euo pipefail
export PATH=/usr/bin:/bin
if (( EUID != 0 )); then
  exec /usr/bin/sudo -n -- /opt/maa-ezgui/helpers/docker "$@"
fi
cd /srv/stacks/redroid
# Match argument boundaries and use only literal arguments in privileged calls.
compose() { exec /usr/bin/env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker compose "$@"; }
case "$#:$*" in
  '1:check-redroid-image')
    # Only test the image selected by the root-owned stack. Never accept an image argument.
    image=$(env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker compose config --images redroid)
    [[ -n $image && $image != *[[:space:]]* ]] || exit 1
    exec /usr/bin/env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker image inspect --format '{{.Id}}' -- "$image" >/dev/null ;;
  '7:compose --profile web ps --services --status running') compose --profile web ps --services --status running ;;
  '6:compose ps -a --format {{.State}}:{{.ExitCode}} redroid') compose ps -a --format '{{.State}}:{{.ExitCode}}' redroid ;;
  '4:compose up -d redroid') compose up -d redroid ;;
  '6:compose --profile web up -d ws-scrcpy') compose --profile web up -d ws-scrcpy ;;
  '7:compose --profile web rm --stop --force ws-scrcpy') compose --profile web rm --stop --force ws-scrcpy ;;
  '5:compose --profile web down --remove-orphans') compose --profile web down --remove-orphans ;;
  '5:exec ws-scrcpy adb connect redroid:5555') exec /usr/bin/env -i PATH=/usr/bin:/bin HOME=/root /usr/bin/docker exec ws-scrcpy adb connect redroid:5555 ;;
  *) echo 'Unsupported docker operation' >&2; exit 64 ;;
esac

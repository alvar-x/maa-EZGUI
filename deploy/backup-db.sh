#!/bin/bash
set -euo pipefail
umask 077
data=${MAA_EZGUI_DATA_DIR:-/var/lib/maa-ezgui}
dest=${1:-"$data/backups/panel-$(date -u +%Y%m%dT%H%M%S%N).db"}
bin=${MAA_EZGUI_BIN:-/opt/maa-ezgui/current/maa-ezgui}
# Self-updated binaries run only with the panel account's privileges.
if (( EUID == 0 )) && [[ $bin == /opt/maa-ezgui/current/maa-ezgui ]]; then
  exec runuser -u maa-ezgui -- "$bin" backup --data-dir "$data" --dest "$dest"
fi
exec "$bin" backup --data-dir "$data" --dest "$dest"

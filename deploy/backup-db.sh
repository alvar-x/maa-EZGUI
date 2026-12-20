#!/bin/bash
set -euo pipefail
umask 077
data=${MAA_EZGUI_DATA_DIR:-/var/lib/maa-ezgui}
dest=${1:-"$data/backups/panel-$(date -u +%Y%m%dT%H%M%S%N).db"}
exec "${MAA_EZGUI_BIN:-/opt/maa-ezgui/current/maa-ezgui}" backup --data-dir "$data" --dest "$dest"

#!/usr/bin/env bash
# Use the same lock, PVE configuration transaction and legacy checks as setup.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
src=$(cd -- "$(dirname -- "${BASH_SOURCE[0]:-$0}")" && pwd -P)
args=()
while (($#)); do
  case $1 in
    -h|--help)
      cat <<'HELP'
bash pve-rollback.sh --ctid ID [--dry-run] [--yes] [--purge-ct]
请与同版 pve-setup.sh 放在一起。先关闭 CT，默认只撤销适配，保留 CT 和磁盘。
--purge-ct 永久销毁本安装器创建的 CT 和磁盘，必须另行输入 CTID，--yes 不跳过。
HELP
      exit 0 ;;
    --ctid) (($# >= 2)) || exit 2; args+=("$1" "$2"); shift ;;
    --dry-run|--yes|--purge-ct) args+=("$1") ;;
    *) echo "未知参数 $1" >&2; exit 2 ;;
  esac
  shift
done
[[ -f $src/pve-setup.sh ]] || { echo '请将同版 pve-setup.sh 放在本脚本旁。' >&2; exit 1; }
exec bash "$src/pve-setup.sh" --rollback "${args[@]}"

#!/usr/bin/env bash
# Also sourced by install.sh, under the shared deployment lock.
install_ledger() {
  python3 -I -B - "$@" <<'LEDGER'
import fcntl, hashlib, json, os, pathlib, stat, subprocess, sys, tempfile

Path = pathlib.Path
root = Path("/opt/maa-ezgui")
stack = Path("/srv/stacks/redroid")
system = Path("/etc/systemd/system")
panel = system / "maa-ezgui.service"
binder = system / "maa-ezgui-binder.service"
cli = Path("/usr/local/bin/maa-ezgui")
state = root / "install-state"
manifest = state / "ledger.json"
paths = [panel, binder, root / "helpers/docker", root / "helpers/panel-update",
         Path("/etc/sudoers.d/maa-ezgui"), cli, root / "current",
         Path("/usr/local/lib/maa-ezgui/binder.py"),
         stack / "docker-compose.yml", stack / ".env", stack / ".env.example",
         stack / "Dockerfile.ws-scrcpy"]
action = sys.argv[1]
os.umask(0o077)

def conflict(message):
    sys.exit(f"冲突：{message}，保留文件，请人工核对。")

def safe(path, directory=False):
    info = path.lstat()
    kind = stat.S_ISDIR if directory else stat.S_ISREG
    if info.st_uid or info.st_mode & 0o022 or not kind(info.st_mode):
        conflict(f"路径不安全 {path}")
    return info

def parents(path):
    for folder in reversed(path.parents):
        if os.path.lexists(folder):
            safe(folder, True)

def snapshot(path, link=False):
    if not os.path.lexists(path):
        return None
    if link and path.is_symlink() and path.lstat().st_uid == 0:
        return {"link": os.readlink(path)}
    info = safe(path)
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1 << 20), b""):
            digest.update(block)
    return {"sha256": digest.hexdigest(), "mode": stat.S_IMODE(info.st_mode), "gid": info.st_gid}

def save(directory=state):
    raw = json.dumps(data, sort_keys=True).encode()
    with tempfile.NamedTemporaryFile(dir=directory, delete=False) as out:
        out.write(hashlib.sha256(raw).hexdigest().encode() + b"\n" + raw)
        out.flush()
        os.fsync(out.fileno())
    os.replace(out.name, directory / manifest.name)

def backup(path):
    return state / f"{paths.index(path)}.orig"

def unit_state(unit):
    return [subprocess.run(["systemctl", option, "--quiet", unit.name]).returncode == 0
            for option in ("is-enabled", "is-active")]

parents(state)
if action in ("plan", "undo"):
    if not os.path.lexists(state):
        print("冲突：没有安装记录（可能已回退），保留全部文件和服务。")
        sys.exit(0)
    safe(state, True)
    if action == "undo":
        lock = root / "deploy.lock"
        if not os.path.lexists(lock):
            conflict("缺少部署锁")
        safe(lock)
        handle = lock.open("rb")
        try:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            conflict("另一个安装、更新或回退正在运行")

if action == "begin" and not os.path.lexists(state):
    # Publish only a complete baseline. No tracked target changes before this rename.
    data = {"schema": 1, "files": {}, "units": {}, "undo": False}
    with tempfile.TemporaryDirectory(dir=root) as temp:
        for path in paths:
            parents(path)
            old = snapshot(path, path in (cli, root / "current"))
            if old and "link" not in old:
                dest = Path(temp) / backup(path).name
                subprocess.run(["cp", "-a", "--", path, dest], check=True)
                if snapshot(dest) != old:
                    conflict(f"无法备份 {path}")
            data["files"][str(path)] = {"before": old, "after": old, "managed": False}
        for unit in (panel, binder):
            data["units"][unit.name] = unit_state(unit)
        save(Path(temp))
        os.rename(temp, state)
    sys.exit(0)

if not os.path.lexists(state) or not os.path.lexists(manifest):
    conflict("缺少完整安装记录")
if stat.S_IMODE(safe(state, True).st_mode) != 0o700:
    conflict("安装记录目录权限异常")
safe(manifest)
checksum, _, raw = manifest.read_bytes().partition(b"\n")
if checksum != hashlib.sha256(raw).hexdigest().encode():
    conflict("安装记录校验失败")
data = json.loads(raw)
files = data["files"]
if (data["schema"] != 1 or set(files) != set(map(str, paths))
        or set(data["units"]) != {panel.name, binder.name}):
    conflict("安装记录版本或路径不匹配")
if data["undo"] and action not in ("plan", "undo"):
    conflict("上次回退未完成")

def current(path):
    parents(path)
    return snapshot(path, path in (cli, root / "current"))

def check(path):
    record = files[str(path)]
    actual = current(path)
    return (actual == record["after"] or ("pending" in record and actual == record["pending"])
            or (data["undo"] and actual == record["before"]))

if action == "replace":
    path, staged = map(Path, sys.argv[2:])
    if path not in paths or not check(path):
        conflict(f"安装期间文件已改变 {path}")
    record = files[str(path)]
    record["after"] = current(path)
    record["pending"] = snapshot(staged, path in (cli, root / "current"))
    record["managed"] = True
    save()
    os.replace(staged, path)
    record["after"] = record.pop("pending")
    save()
    sys.exit(0)

conflicts = []
managed = []
known = {manifest}
for path in paths:
    record = files[str(path)]
    old = record["before"]
    if old and "link" not in old:
        known.add(backup(path))
        if snapshot(backup(path)) != old:
            conflicts.append(f"备份不匹配 {path}")
    if record["managed"]:
        managed.append(path)
        if not check(path):
            conflicts.append(f"安装后已修改 {path}")
if set(state.iterdir()) - known:
    conflicts.append(f"安装记录目录含未知文件 {state}")
if conflicts:
    conflict("、".join(conflicts))
if action == "begin":
    sys.exit(0)
units = [unit for unit in (panel, binder) if unit in managed]
for unit in units:
    print(f"停止并取消自启 {unit.name}，恢复原服务状态")
for path in managed:
    print("恢复" if files[str(path)]["before"] else "移除", path)
if action != "undo":
    sys.exit(0)

data["undo"] = True
save()
for unit in units:
    if unit.exists():
        subprocess.run(["systemctl", "disable", "--now", unit.name], check=True)
for path in managed:
    old = files[str(path)]["before"]
    if not check(path):
        conflict(f"回退期间文件已改变 {path}")
    if current(path) == old:
        continue
    if old is None:
        path.unlink()
        continue
    with tempfile.TemporaryDirectory(dir=path.parent) as temp:
        staged = Path(temp) / "original"
        if "link" in old:
            staged.symlink_to(old["link"])
        else:
            subprocess.run(["cp", "-a", "--", backup(path), staged], check=True)
        os.replace(staged, path)
if units:
    subprocess.run(["systemctl", "daemon-reload"], check=True)
for unit in reversed(units):
    enabled, active = data["units"][unit.name]
    if enabled:
        subprocess.run(["systemctl", "enable", unit.name], check=True)
    if active:
        subprocess.run(["systemctl", "start", unit.name], check=True)
# Retire the ledger atomically. Never recursively delete a managed directory.
with tempfile.TemporaryDirectory(dir=root) as temp:
    retired = Path(temp) / "retired"
    if set(state.iterdir()) - known:
        conflict(f"安装记录目录含未知文件 {state}")
    state.rename(retired)
print("安装回退完成。")
LEDGER
}

if [[ ${BASH_SOURCE[0]} != "$0" ]]; then return 0; fi
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
dry=0 yes=0
for arg in "$@"; do
  case $arg in
    --dry-run) dry=1 ;;
    --yes) yes=1 ;;
    --help|-h)
      echo 'bash bootstrap-rollback.sh [--dry-run] [--yes]'
      echo '按安装记录撤销服务和受管文件，保留数据库、游戏数据、配置、镜像和系统包。'
      echo '面板版本回退请用 deploy/deploy.sh rollback。'
      exit 0 ;;
    *) echo "未知参数 $arg" >&2; exit 2 ;;
  esac
done
echo '撤销标准安装，保留数据库、游戏数据、用户配置、Docker 和系统包。面板版本回退请用 deploy/deploy.sh rollback。'
((dry || EUID == 0)) || { echo '请使用 root 执行。' >&2; exit 1; }
install_ledger plan
if ((dry)) || [[ ! -d /opt/maa-ezgui/install-state ]]; then exit 0; fi
if ((!yes)); then
  read -r -p '确认停止受管服务并按记录恢复文件？[y/N] ' answer
  [[ ${answer,,} == y || ${answer,,} == yes ]] || exit 1
fi
install_ledger undo

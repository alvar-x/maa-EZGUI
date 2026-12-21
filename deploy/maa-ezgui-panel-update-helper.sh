#!/bin/bash
# Invoked only through the dedicated sudoers entry. Never execute a staged
# binary as root or interpret service-writable data as a shell command.
set -euo pipefail
export PATH=/usr/bin:/bin LC_ALL=C
umask 077
[[ $# == 2 && $1 == apply && $2 =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]] || exit 64
(( EUID == 0 )) || exit 77
version=$2
root=/opt/maa-ezgui
cd "$root"
exec 9>deploy.lock
flock -n 9
old=$(readlink current)
target=releases/$version
[[ $old =~ ^releases/[A-Za-z0-9][A-Za-z0-9._-]*$ && $old != "$target" &&
   -x $old/maa-ezgui && ! -L $old && ! -L $old/maa-ezgui && ! -L releases ]] || exit 65
tmp=$(mktemp -d releases/.panel.XXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT

# Open every untrusted component without following links, pin the descriptors,
# and verify a private root-owned copy. Never feed arbitrary paths to sha256sum.
python3 -I -B - "$version" "$tmp" <<'PY'
import os, re, stat, sys

directory = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW
fd = os.open("/var/lib/maa-ezgui", directory)
for name in ("updates", "panel", sys.argv[1]):
    fd = os.open(name, directory, dir_fd=fd)

def regular(name, limit):
    src = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
    st = os.fstat(src)
    if not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or not 0 < st.st_size <= limit:
        sys.exit("Invalid staged file")
    return os.fdopen(src, "rb")

os.chdir(sys.argv[2])
with regular("maa-ezgui.sha256", 128) as src:
    digest = src.read(129)
if not re.fullmatch(rb"[0-9a-fA-F]{64}  maa-ezgui\n?", digest):
    sys.exit("Invalid checksum entry")
with open("maa-ezgui.sha256", "xb") as out:
    out.write(digest)
limit = 128 << 20
with regular("maa-ezgui", limit) as src, open("maa-ezgui", "xb") as out:
    while chunk := src.read(1 << 20):
        if out.tell() == 0 and not chunk.startswith(b"\x7fELF"):
            sys.exit("Not an ELF executable")
        if out.tell() + len(chunk) > limit:
            sys.exit("Executable too large")
        out.write(chunk)
    if not out.tell():
        sys.exit("Empty executable")
PY
(cd "$tmp" && sha256sum -c --strict maa-ezgui.sha256)
if [[ -e $target || -L $target ]]; then
  # An explicit retry after rollback may only select identical immutable bytes.
  [[ ! -L $target && ! -L $target/maa-ezgui && -f $target/maa-ezgui && -x $target/maa-ezgui ]] || exit 65
  cmp -s -- "$tmp/maa-ezgui" "$target/maa-ezgui"
else
  chown root:root "$tmp" "$tmp/maa-ezgui"
  chmod 0755 "$tmp" "$tmp/maa-ezgui"
  mv -T -- "$tmp" "$target"
fi

# Read only the port, never source the environment file.
port=8088
if [[ -f /etc/maa-ezgui/environment ]]; then
  while IFS= read -r line || [[ -n $line ]]; do
    if [[ $line =~ ^[[:space:]]*MAA_EZGUI_LISTEN=[^[:space:]]*:([0-9]{1,5})[\"\']?[[:space:]]*$ ]]; then
      port=$((10#${BASH_REMATCH[1]}))
    fi
  done < /etc/maa-ezgui/environment
fi
(( port > 0 && port <= 65535 )) || exit 65

# This unit lives outside the panel's cgroup and survives its termination.
worker=$(cat <<'PY'
import fcntl, json, os, subprocess, sys, time

version, port, old = sys.argv[1:]
os.chdir("/opt/maa-ezgui")
lock = open("deploy.lock", "a")
fcntl.flock(lock, fcntl.LOCK_EX)
if os.readlink("current") != "releases/" + version or os.readlink("previous") != old:
    sys.exit("Deployment changed while waiting for lock")
restart = ["/usr/bin/systemctl", "restart", "maa-ezgui.service"]
url = "http://127.0.0.1:" + port + "/health/ready"
if subprocess.call(restart) == 0:
    for _ in range(20):
        try:
            body = subprocess.check_output(["/usr/bin/curl", "-q", "--noproxy", "*", "-fsS",
                "--max-time", "2", "--max-filesize", "65536", url])
            health = json.loads(body)
            if isinstance(health, dict) and health.get("status") == "ready" and health.get("version") == version:
                sys.exit(0)
        except (OSError, ValueError, RecursionError, subprocess.CalledProcessError):
            pass
        time.sleep(1)
# Reuse the already validated previous link, keeping previous for inspection.
os.symlink(os.readlink("previous"), "current.rollback")
os.replace("current.rollback", "current")
subprocess.run(restart, check=True)
sys.exit("Readiness check failed, previous release restored")
PY
)
switch_link() {
  ln -sfnT -- "$1" "$2.new"
  mv -Tf -- "$2.new" "$2"
}
switch_link "$old" previous
switch_link "$target" current
if ! systemd-run --unit=maa-ezgui-self-update-restart --collect --quiet \
    /usr/bin/python3 -I -B -c "$worker" "$version" "$port" "$old"; then
  switch_link "$old" current
  exit 1
fi

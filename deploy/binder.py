"""Prepare Android Binder nodes on a Linux host, never inside an LXC."""
import argparse
import fcntl
import os
from pathlib import Path
import re
import struct
import subprocess
import tempfile

NAMES = ("binder", "hwbinder", "vndbinder")


def run(*args):
    subprocess.run(args, check=True)


def is_container():
    check = subprocess.run(["systemd-detect-virt", "--container", "--quiet"])
    if check.returncode not in (0, 1):
        raise RuntimeError("不能确认容器环境")
    return check.returncode == 0 or Path("/run/systemd/container").exists()


def ensure_fs(root):
    if "binder" not in Path("/proc/filesystems").read_text().split():
        run("modprobe", "binder_linux")
    if root.is_symlink():
        raise RuntimeError(f"拒绝符号链接 {root}")
    root.mkdir(mode=0o755, exist_ok=True)
    if not root.is_mount():
        if any(root.iterdir()):
            raise RuntimeError(f"拒绝覆盖非空目录 {root}")
        run("mount", "-t", "binder", "binder", str(root))
    run("findmnt", "-n", "-M", str(root), "-t", "binder")
    # Buffered read-write streams require seek support; binder-control only needs ioctl.
    with (root / "binder-control").open("rb+", buffering=0) as control:
        for name in NAMES:
            path = root / name
            if not path.exists():
                # BINDER_CTL_ADD: _IOWR('b', 1, struct binderfs_device)
                fcntl.ioctl(control, 0xC1086201, struct.pack("256sII", name.encode(), 0, 0))
            if path.is_symlink() or not path.is_char_device():
                raise RuntimeError(f"无效的 Binder 节点 {path}")


def rules(root, devices, privileged=False):
    lines = []
    if privileged:
        lines.append("lxc.cap.drop =")
        lines.append("lxc.apparmor.profile = unconfined")
    for name, dev in zip(NAMES, devices):
        lines.append(f"lxc.cgroup2.devices.allow = c {os.major(dev)}:{os.minor(dev)} rwm")
        lines.append(f"lxc.mount.entry = {root}/{name} dev/{name} none bind,create=file 0 0")
    return "\n".join(lines) + "\n"


def prepare(ctid, uid):
    if is_container():
        raise RuntimeError("容器内禁止配置内核，请先在宿主机准备 Binder")
    root = Path("/dev/binderfs" if not ctid else f"/dev/maa-ezgui-binder-{ctid}")
    ensure_fs(root)
    if not ctid:
        return
    # The private mount is never exposed wholesale. Bind the original inodes,
    # as mknod alone cannot reproduce binderfs file operations.
    devices = []
    for name in NAMES:
        node = root / name
        os.chown(node, uid, uid)
        # Android servicemanager and apps run as non-root inside the CT; keep
        # binder-control 0600 and isolate nodes inside this CT's private mount.
        node.chmod(0o666)
        devices.append(node.stat().st_rdev)
    with tempfile.NamedTemporaryFile(mode="w", dir="/run", delete=False) as out:
        out.write(rules(root, devices, privileged=(uid == 0)))
    os.replace(out.name, f"/run/maa-ezgui-binder-{ctid}.conf")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--ctid")
    parser.add_argument("--uid", type=int, choices=(0, 100000), default=0)
    args = parser.parse_args()
    if args.ctid is not None and not re.fullmatch(r"[1-9][0-9]{2,8}", args.ctid):
        parser.error("无效的 CTID")
    try:
        prepare(args.ctid, args.uid)
    except (OSError, RuntimeError, subprocess.CalledProcessError) as exc:
        raise SystemExit(f"Binder 准备失败：{exc}。请核对当前内核的 binder_linux 和 binderfs 支持。")

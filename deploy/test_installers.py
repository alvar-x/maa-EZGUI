"""Offline checks. Never invoke pct, systemctl, apt or a real mount."""
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import tempfile
import unittest
from unittest import mock

HERE = Path(__file__).resolve().parent
PVE = HERE / "pve-setup.sh"
spec = importlib.util.spec_from_file_location("binder", HERE / "binder.py")
binder = importlib.util.module_from_spec(spec)
spec.loader.exec_module(binder)


class InstallerTests(unittest.TestCase):
    def test_local_bundle_includes_installer_inputs(self):
        install = (HERE / "install.sh").read_text()
        inputs = set(re.findall(r'\$src/([\w.-]+)', install))
        self.assertIn("maa-ezgui-panel-update-helper.sh", inputs)
        # Include the dynamic $src/$file and $src/$unit loops too.
        inputs.update(shlex.split(re.search(r'for file in (.*?); do', install).group(1)))
        inputs.update(shlex.split(re.search(r'units=\(([^)]*)\)', install).group(1)))
        files = shlex.split(re.search(r'\bfiles=\(([^)]*)\)', PVE.read_text()).group(1))
        self.assertFalse(inputs.difference(files))
        for name in files:
            self.assertTrue((HERE / name).is_file(), name)

    def test_prompt_eof(self):
        script = PVE.read_text()
        prompts = [line for line in script.splitlines() if 'read -r -p' in line]
        for prompt in prompts:
            self.assertIn("|| die '输入中断，已取消'", prompt)

    def test_pct_create_umask(self):
        source = PVE.read_text()
        create = source.split('pveam download "$templates" "$template"\n  fi\n', 1)[1].split('  echo "已创建 CT', 1)[0]
        stub = """
set -eu
umask 077
id=221 token=created hostname=maa-test volume=template cores=4 memory=6144 storage=local-lvm disk=40 bridge=vmbr0
pct() { [[ $4 == --hostname && $5 == maa-test && $6 == --unprivileged && $7 == 0 ]]; umask; mkdir ct; }
"""
        with tempfile.TemporaryDirectory() as folder:
            masks = subprocess.check_output(["bash", "-c", stub + create + "umask"],
                                            cwd=folder, text=True)
            self.assertEqual(masks.splitlines(), ["0022", "0077"])
            self.assertEqual((Path(folder) / "ct").stat().st_mode & 0o777, 0o755)

    def test_plans(self):
        for args, expected in [
            ([], "Debian 12 特权 CT"),
            (["--create"], "共享内核风险"),
            (["--create"], "强隔离请用独立 VM 运行 bootstrap.sh"),
            (["--create"], "lxc.cap.drop 与 AppArmor"),
            (["--ctid", "221"], "保留原特权类型"),
            (["--ctid", "221"], "已停止"),
            (["--create", "--ctid", "221", "--gpu", "renderD128"], "renderD128"),
            (["--rollback", "--ctid", "221"], "撤销"),
        ]:
            output = subprocess.check_output(["bash", PVE, "--dry-run", *args], text=True)
            self.assertIn(expected, output)
        for args in [
            ["--ctid", "1"], ["--ctid", "../123"], ["--gpu", "/dev/sda"],
            ["--rollback"], ["--create", "--rollback", "--ctid", "221"],
            ["--ctid", "221", "--hostname", "bad"], ["--create", "--hostname", "bad/dir"],
            ["--disk", "0"], ["--bridge", "br,tag=1"], ["--storage", "a:b"],
        ]:
            result = subprocess.run(["bash", PVE, "--dry-run", *args], capture_output=True)
            self.assertNotEqual(result.returncode, 0, args)

    def test_resource_prompts(self):
        # Stop before any host checks or writes, even when run as root on PVE.
        plan, marker, _ = PVE.read_text().partition("((EUID == 0))")
        self.assertTrue(marker)
        for args, answers, expected in [
            (["--create"], "yes\nYES\nyes\nY\n\n", "4 核 / 6144 MiB / 40 GiB"),
            ([], "\n\n\n0\n2\n4G\n4096\n30\n", "2 核 / 4096 MiB / 30 GiB"),
            (["--create", "--memory", "8192"], "\n\n6\n50\n", "6 核 / 8192 MiB / 50 GiB"),
            (["--create"], "1\n221\nbad/dir\nmaa-test\n\n\n\n", "CT 221，主机名 maa-test"),
            (["--create", "--ctid", "222", "--hostname", "game"], "\n\n\n", "CT 222，主机名 game"),
            (["--create", "--ctid", "223", "--yes"], "", "主机名 maa-ezgui-223"),
            (["--create", "--yes"], "", "4 核 / 6144 MiB / 40 GiB"),
            (["--ctid", "221"], "", "已停止"),
            (["--rollback", "--ctid", "221"], "", "撤销"),
        ]:
            out = subprocess.check_output(["bash", "-c", plan, str(PVE), *args],
                                          input=answers, text=True, stderr=subprocess.PIPE)
            self.assertIn(expected, out)
        result = subprocess.run(["bash", "-c", plan, str(PVE), "--create"],
                                input="2\n", text=True, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("输入中断", result.stderr)

    def test_bootstrap_choices(self):
        # Run the real argument parser and questions, excluding all host operations.
        source = (HERE / "bootstrap.sh").read_text()
        plan = source[:source.index("echo '1. 主机预检")] + "archive=test.tar.gz\n"
        plan += source[source.index("choose_step()"):source.index("# Probe without writing apt caches")]
        plan += 'echo "$apt:$build_screen:$prepare_maa:$pull:$start ${installer[*]}"'
        def run(args, answers):
            return subprocess.run(["bash", "-c", plan, "/bootstrap.sh", *args],
                                  input=answers, text=True, capture_output=True)
        default = run([], "yes\n\nY\nyes\n\ny\n")
        self.assertEqual(default.returncode, 0, default.stderr)
        self.assertIn("/latest/download/", default.stdout)
        self.assertIn("1:1:1:1:0", default.stdout)
        custom = run([], "../bad\nv0.1\nmaybe\nn\nno\nY\nNO\nyes\n")
        self.assertIn("/download/v0.1/", custom.stdout)
        self.assertIn("0:0:1:0:0", custom.stdout)
        self.assertIn("--skip-build-ws-scrcpy", custom.stdout)
        flags = ["--release", "v1", "--skip-apt", "--skip-build-ws-scrcpy",
                 "--skip-maa-cli", "--skip-pull", "--start-redroid"]
        self.assertIn("0:0:0:0:1", run(flags, "yes\n").stdout)
        for mode in ["--dry-run", "--yes"]:
            self.assertIn("1:1:1:1:0", run([mode], "").stdout)
        self.assertNotEqual(run(flags, "\n").returncode, 0)
        self.assertNotEqual(run([], "").returncode, 0)

    def test_resumable_downloads(self):
        def helpers(path):
            return re.search(r"^download\(\) \{.*?^verify\(\) \{.*?^\}", path.read_text(), re.M | re.S)[0]

        script = helpers(HERE / "bootstrap.sh")
        self.assertEqual(script, helpers(PVE))
        script += r"""
sleep() { SECONDS=$((SECONDS + 3)); }
curl() {
  echo "$*" >> calls
  while [[ $1 != --output ]]; do shift; done
  case $(wc -l < calls) in
    1) printf part > "$2"; return 18 ;;
    2) [[ $(cat "$2") == part ]] || return 1
       if [[ $reject == 1 ]]; then echo 416; return 22; fi
       printf ial >> "$2" ;;
    3) [[ ! -e $2 ]] || return 1
       printf partial > "$2" ;;
    *) return 1 ;;
  esac
}
download https://example.org/asset asset
verify "$(printf partial | sha256sum | cut -d' ' -f1)" asset
if verify "$(printf '%064d' 0)" asset; then exit 1; fi
[[ ! -e asset ]]
"""
        for reject in ("0", "1"):
            with tempfile.TemporaryDirectory() as folder:
                result = subprocess.run(["bash", "-euo", "pipefail", "-c", script], cwd=folder,
                                        env={"reject": reject}, text=True, capture_output=True, timeout=3)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout, "")
                calls = (Path(folder) / "calls").read_text().splitlines()
                self.assertEqual(len(calls), 2 + int(reject))
                self.assertIn("--max-time 14400", calls[0])
                self.assertLess(int(re.search(r"--max-time (\d+)", calls[1])[1]), 14400)
                for call in calls:
                    self.assertIn("--proto =https --proto-redir =https", call)
                    self.assertIn("--speed-limit 1024 --speed-time 600", call)
                    self.assertIn("-C -", call)
                    self.assertIn("--silent --show-error", call)

    def test_maa_install_monitor(self):
        source = (HERE / "bootstrap.sh").read_text()
        monitor = source[source.index("install_maa()"):source.index("# GitHub release asset digests")]
        self.assertIn("14400 600", monitor)
        # Run the real supervisor with short deadlines and a disposable CLI.
        script = 'sudo() { shift 2; exec "$@"; }\n' + monitor + 'install_maa'
        script = script.replace("/var/lib/maa-ezgui", '"$PWD"').replace("/usr/local/bin/maa", "./maa")
        with tempfile.TemporaryDirectory() as folder:
            cli = Path(folder) / "maa"
            def run(body, limits="4 0.5"):
                cli.write_text("#!/bin/bash\n" + body)
                cli.chmod(0o755)
                return subprocess.run(["bash", "-eu", "-c", script.replace("14400 600", limits)],
                                      cwd=folder, text=True, capture_output=True, timeout=6)

            for action in ("printf +", "printf + >> .cache/maa/archive.partial"):
                result = run("mkdir -p .cache/maa; for i in {1..8}; do " + action + "; sleep .1; done; echo done")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn("done", result.stderr)
            result = run("""trap 'touch stopped; exit' TERM
sleep 30""")
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("10 分钟", result.stderr)
            self.assertTrue((Path(folder) / "stopped").exists())
            result = run("while true; do echo busy; sleep .1; done", "0.5 4")
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("4 小时", result.stderr)

    def test_compose_package_selection(self):
        # Stub apt-cache, and execute only the package selection loop in dry mode.
        script = (HERE / "bootstrap.sh").read_text()
        plan = script[script.index("  packages=()"):script.index("  if ((${#packages[@]}))")]
        for candidate, expected in [("none", "1:"), ("docker-compose-v2", "0:docker-compose-v2"),
                                    ("docker-compose-plugin", "0:docker-compose-plugin")]:
            setup = """
set -eu
compose_fallback=0
required=(docker-compose-plugin)
optional=()
available() { [[ $1 == "$candidate" ]]; }
dpkg-query() { return 1; }
"""
            result = subprocess.check_output(
                ["bash", "-c", setup + plan + 'echo "$compose_fallback:${packages[*]}"'],
                env={"candidate": candidate}, text=True)
            self.assertEqual(result.splitlines()[-1], expected)

    def test_separate_optional_packages(self):
        source = (HERE / "bootstrap.sh").read_text()
        block = source[source.index("if ((!apt)); then"):source.index("# Never unpack")]
        stub = """
set -euo pipefail
required=(curl sudo)
optional=(aapt apksigner)
dry=0 apt=1
if [[ $which == only ]]; then required=(); fi
if [[ $which == skip ]]; then apt=0; required=(); fi
available() { [[ $which != unavailable ]]; }
approved() { [[ $which != decline ]]; }
confirm() { :; }
show() { :; }
command() { return 1; }
die() { echo "$*" >&2; exit 1; }
apt-get() {
  echo "$*"
  case "$which:$*" in
    index:update|only:update|required:*curl*|optional:*aapt*) return 1 ;;
  esac
}
"""
        for which in ("optional", "unavailable", "decline", "only", "skip", "required", "index"):
            result = subprocess.run(["bash", "-c", stub + block], text=True,
                                    env={"which": which}, capture_output=True)
            self.assertEqual(result.returncode == 0, which not in ("required", "index"), result.stderr)
            if which in ("required", "index"):
                self.assertIn("失败", result.stderr)
                self.assertNotIn("aapt", result.stdout)
                continue
            self.assertIn("APK 本地验签和更新", result.stderr)
            self.assertIn("sudo apt-get install -y aapt apksigner", result.stderr)
            calls = [line for line in result.stdout.splitlines() if line.startswith("install ")]
            expected = [] if which in ("only", "skip") else ["install -y --no-remove curl sudo"]
            if which == "optional":
                expected.extend(["install -y --no-remove aapt", "install -y --no-remove apksigner"])
            self.assertEqual(calls, expected)

    def test_compose_shadow_recovery(self):
        source = (HERE / "bootstrap.sh").read_text()
        block = source[source.index("compose_ready()"):source.index("  if ! systemctl is-active --quiet docker.service")]
        block = block.replace("/usr/local/lib/docker/cli-plugins", "$PWD/plugins").replace("/usr", "$PWD/usr")
        script = """
set -euo pipefail
apt=1 dry=0 compose_fallback=0 arch=amd64 cpu=x86_64 workspace=$PWD
die() { exit 1; }
env() { grep -qx verified plugins/docker-compose; }
stat() { if [[ $2 == %u ]]; then echo 0; else command stat "$@"; fi; }
temp_dir() { :; }
confirm() { echo confirmed; }
download() { echo verified > "$2"; }
verify() { [[ $valid == 1 && $(cat "$2") == verified ]]; }
""" + block + "fi"
        with tempfile.TemporaryDirectory() as tmp:
            plugin = Path(tmp) / "plugins/docker-compose"
            plugin.parent.mkdir(mode=0o755)
            plugin.write_text("broken")
            def run(valid):
                return subprocess.run(["bash", "-c", script], cwd=tmp, text=True, capture_output=True,
                                      env={"valid": str(valid)})
            self.assertNotEqual(run(0).returncode, 0)
            self.assertEqual(list(plugin.parent.iterdir()), [plugin])
            self.assertEqual(plugin.read_text(), "broken")
            plugin.rename(plugin.with_name("old"))
            plugin.symlink_to("old")
            self.assertNotEqual(run(1).returncode, 0)
            self.assertTrue(plugin.is_symlink())
            plugin.unlink()
            plugin.with_name("old").rename(plugin)
            result = run(1)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("confirmed", result.stdout)
            self.assertEqual(plugin.read_text().strip(), "verified")
            self.assertEqual([p.read_text() for p in plugin.parent.glob(".docker-compose.backup.*")], ["broken"])
            self.assertNotIn("confirmed", run(1).stdout)

    def test_missing_systemd_run_warns(self):
        source = (HERE / "install.sh").read_text()
        self.assertNotIn("systemd-run", source[source.index("for tool in "):source.index("do\n  command -v")])
        check = source[source.index("if ! PATH=/usr/bin:/bin command -v systemd-run"):source.index("[[ -x /usr/bin/docker")]
        with tempfile.TemporaryDirectory() as tmp:
            result = subprocess.run(["bash", "-eu", "-c", check.replace("/usr/bin:/bin", tmp)],
                                    capture_output=True, text=True, check=True)
            self.assertIn("systemd-run", result.stderr)
            self.assertIn("继续安装", result.stderr)

    def test_managed_permissions(self):
        source = (HERE / "install.sh").read_text()
        block = source[source.index("trusted() {"):source.index("units=(")]
        script = """
set -eu
die() { exit 1; }
stat() { if [[ $2 == %u ]]; then echo "$owner"; else command stat "$@"; fi; }
install() { shift 4; command install "$@"; }
install_ledger() { mv -Tf -- "$3" "$2"; }
""" + block + 'normalize_managed ./helper 755'
        with tempfile.TemporaryDirectory() as tmp:
            helper = Path(tmp) / "helper"
            helper.write_text("original")
            def run(owner):
                return subprocess.run(["bash", "-c", script], cwd=tmp, env={"owner": str(owner)}, capture_output=True)
            helper.chmod(0o664)
            self.assertNotEqual(run(0).returncode, 0)
            helper.chmod(0o640)
            self.assertNotEqual(run(1000).returncode, 0)
            self.assertEqual(run(0).returncode, 0)
            self.assertEqual(helper.stat().st_mode & 0o777, 0o755)
            self.assertEqual(helper.read_text(), "original")
            helper.rename(helper.with_name("target"))
            helper.symlink_to("target")
            self.assertNotEqual(run(0).returncode, 0)

    def test_maa_partial_install(self):
        source = (HERE / "bootstrap.sh").read_text()
        self.assertEqual(source.count("maa --batch install --force stable --test-time 0"), 2)
        check = source[source.index("maa_data_ready()"):source.index("# Match the restricted helper")]
        with tempfile.TemporaryDirectory() as folder:
            data = Path(folder)
            check = check.replace("/usr/local/bin/maa", "./maa").replace("/var/lib/maa-ezgui/maa", "./managed")
            self.assertIn("libatomic1", source)
            check = check.replace("cd /var/lib/maa-ezgui", "cd .")
            script = 'set -eu; dry=1; prepare_maa=1; data=.; prepare_cli() { echo retry; }; ' + check
            def run():
                return subprocess.check_output(["bash", "-c", script], cwd=data, text=True).strip()
            (data / "maa").touch(mode=0o755)
            self.assertEqual(run(), "retry")
            (data / "lib").mkdir()
            (data / "lib/libMaaCore.so").write_bytes(b"core")
            self.assertEqual(run(), "retry")
            (data / "resource/tasks").mkdir(parents=True)
            (data / "resource/tasks/tasks.json").write_text("{}")
            self.assertEqual(run(), "")

            probe = 'set -o pipefail; timeout() { echo "$version"; return "$rc"; }; ' + script.replace("dry=1", "dry=0")
            for version, rc, warn in [("MaaCore v6.23.5", 0, False), ("  maacore : V6.2-rc.1 ", 0, False),
                                      ("MaaCore:6.2+build.7", 0, False), ("MaaCore v6.2 garbage", 0, True),
                                      ("maa-cli v0.7.8", 0, True), ("MaaCore v6.23.5", 1, True)]:
                result = subprocess.run(["bash", "-c", probe], cwd=data, env={"version": version, "rc": str(rc)},
                                        text=True, capture_output=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual("警告" in result.stderr, warn, version)
                if warn:
                    self.assertIn("libatomic1", result.stderr)
                    self.assertIn("maa version", result.stderr)
            (data / "maa").unlink()
            self.assertEqual(run(), "retry")
            managed = data / "managed/current/bin/maa"
            managed.parent.mkdir(parents=True)
            managed.touch(mode=0o755)
            self.assertEqual(run(), "")

    def test_panel_address(self):
        with tempfile.TemporaryDirectory() as tmp:
            env = Path(tmp) / "environment"
            for name in ("install.sh", "bootstrap.sh", "deploy.sh"):
                source = (HERE / name).read_text()
                start = source.index("panel_address() {")
                script = source[start:source.index("\n}", start)+2] + '\npanel_address "$1"'
                for value, expected in [
                    ("", "127.0.0.1:8088"),
                    (":9090", "127.0.0.1:9090"),
                    ('"0.0.0.0:9080"', "127.0.0.1:9080"),
                    ("'198.51.100.10:9000'", "198.51.100.10:9000"),
                    ("[::1]:8090", "[::1]:8090"),
                ]:
                    env.write_text("OTHER=$(touch unexpected)\n#MAA_EZGUI_LISTEN=:9999\nMAA_EZGUI_LISTEN=" + value)
                    out = subprocess.check_output(["bash", "-eu", "-c", script, name, env],
                                                  cwd=tmp, text=True)
                    self.assertEqual(out.strip(), expected, (name, value))
                    self.assertFalse((Path(tmp) / "unexpected").exists())

    def test_doctor_redroid_image(self):
        source = (HERE / "doctor.sh").read_text()
        check = source[source.index("  redroid_image="):source.index("  for service in redroid")]
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / ".env").write_text("OTHER=$(touch unexpected)\nexport REDROID_IMAGE = 'redroid/redroid:13.0.0-latest' # native\n")
            image = subprocess.check_output(["bash", "-eu", "-c", "compose=.\n" + check + 'echo "$redroid_image"'],
                                            cwd=tmp, text=True)
            self.assertEqual(image.strip(), "redroid/redroid:13.0.0-latest")
            self.assertFalse((Path(tmp) / "unexpected").exists())

    def test_install_cli_and_readiness(self):
        source = (HERE / "install.sh").read_text()
        address = source[source.index("panel_address() {"):source.index("preflight() {")]
        trusted = source[source.index("trusted() {"):source.index("normalize_managed() {")]
        check = source[source.index("check_cli() {"):source.index("if [[ -e /usr/local/bin/maa-ezgui")]
        finish = source[source.index("if [[ ! -d /usr/local/bin ]]"):]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "bin").mkdir()
            (root / "environment").write_text("MAA_EZGUI_LISTEN=:9123")
            script = """
set -eu
root=$PWD
die() { echo "$1" >&2; exit 1; }
stat() { if [[ $2 == %u ]]; then echo 0; else command stat "$@"; fi; }
chown() { [[ $1 == -h && $2 == root:root ]]; }
install_ledger() { mv -Tf -- "$3" "$2"; }
systemctl() { :; }
curl() { echo "$@" >&2; echo 200; }
""" + trusted + check + address.replace("/etc/maa-ezgui/environment", "./environment") + finish.replace("/usr/local/bin", "./bin")
            cli = root / "bin/maa-ezgui"
            cli.write_bytes(b"legacy")
            cli.chmod(0o755)
            (root / "backups").symlink_to(root / "bin")
            self.assertNotEqual(subprocess.run(["bash", "-c", script], cwd=tmp, capture_output=True).returncode, 0)
            self.assertEqual(cli.read_bytes(), b"legacy")
            (root / "backups").unlink()
            for _ in range(2):
                result = subprocess.run(["bash", "-c", script], text=True, cwd=tmp,
                                        capture_output=True, check=True, timeout=3)
                self.assertIn("http://127.0.0.1:9123/health/ready", result.stderr)
                self.assertEqual(cli.readlink(), root / "current/maa-ezgui")
                self.assertEqual([f.read_bytes() for f in (root / "backups").iterdir()], [b"legacy"])

    def test_deploy_health_bypasses_proxy(self):
        source = (HERE / "deploy.sh").read_text()
        health = source[source.index("panel_address() {"):source.index('switch_link "$target" current')]
        script = """
set -eu
local_only=0
systemctl() { :; }
curl() { echo "$@" >&2; }
""" + health.replace("/etc/maa-ezgui/environment", "./environment") + "health"
        with tempfile.TemporaryDirectory() as tmp:
            for port in (8088, 9000):
                if port != 8088:
                    (Path(tmp) / "environment").write_text(f'MAA_EZGUI_LISTEN="0.0.0.0:{port}"')
                result = subprocess.run(["bash", "-c", script], cwd=tmp, capture_output=True, text=True, check=True)
                calls = result.stderr.splitlines()
                self.assertEqual(len(calls), 2)
                for call, probe in zip(calls, ("live", "ready")):
                    self.assertTrue(call.startswith("-q --noproxy * "))
                    self.assertIn(f"http://127.0.0.1:{port}/health/" + probe, call)

    def test_local_archive_architecture(self):
        check = PVE.read_text().split("<<'ELF'\n", 1)[1].split("\nELF", 1)[0]
        with tempfile.TemporaryDirectory() as tmp:
            exe = Path(tmp) / "maa-ezgui"
            for machine in (62, 183):
                exe.write_bytes(b"\x7fELF\x02\x01" + bytes(12) + machine.to_bytes(2, "little"))
                result = subprocess.run(["python3", "-I", "-B", "-", exe], text=True,
                                        input=check, capture_output=True)
                self.assertEqual(result.returncode == 0, machine == 62)

    def test_nonseekable_binder_control(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            os.mkfifo(root / "binder-control")
            with mock.patch.object(Path, "read_text", return_value="nodev binder"), \
                    mock.patch.object(Path, "is_mount", return_value=True), \
                    mock.patch.object(Path, "is_char_device", return_value=True), \
                    mock.patch.object(binder, "run"), mock.patch.object(binder.fcntl, "ioctl") as ioctl:
                binder.ensure_fs(root)
            self.assertEqual(ioctl.call_count, len(binder.NAMES))
            self.assertTrue(ioctl.call_args.args[0].closed)

    def test_private_devices(self):
        root = Path("/dev/maa-ezgui-binder-221")
        for major in (235, 511):
            rules = binder.rules(root, [os.makedev(major, i) for i in range(3)])
            self.assertEqual(len(rules.splitlines()), 6)
            self.assertNotIn("*", rules)
            self.assertNotIn("binder-control", rules)
            for i, name in enumerate(binder.NAMES):
                self.assertIn(f"c {major}:{i} rwm", rules)
                self.assertIn(f"{root}/{name} dev/{name} none bind,create=file", rules)

    def test_no_kernel_setup_in_container(self):
        with mock.patch.object(binder, "is_container", return_value=True), \
                mock.patch.object(binder, "ensure_fs") as mount:
            with self.assertRaises(RuntimeError):
                binder.prepare(None, 0)
            mount.assert_not_called()

    def test_config_transaction(self):
        # Exercise the exact Perl block against a disposable PVE::LXC::Config.
        perl = PVE.read_text().split("<<'PERL'\n", 1)[1].split("\nPERL", 1)[0]
        stub = """
use JSON::PP;
sub PVE::Cluster::cfs_update {}
sub PVE::LXC::check_running { return $ENV{BUSY} }
sub PVE::LXC::Config::check_lock {}
sub PVE::LXC::Config::lock_config { $_[2]->() }
sub PVE::LXC::Config::option_exists { 1 }
sub PVE::LXC::Config::load_config { decode_json($ENV{CONFIG}) }
sub PVE::LXC::Config::write_config {
    open my $fh, '>', 'out.json' or die $!;
    print $fh encode_json($_[2]);
}
"""
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "out.json"

            def change(config, action, gpu="", busy=False, fail=False):
                out.unlink(missing_ok=True)
                result = subprocess.run(
                    ["perl", "-", "221", tmp, gpu, action], cwd=tmp,
                    input=stub + perl, text=True, capture_output=True,
                    env={"CONFIG": json.dumps(config), "BUSY": str(int(busy))},
                )
                self.assertEqual(result.returncode != 0, fail, result.stderr)
                if fail:
                    self.assertFalse(out.exists())
                return json.loads(out.read_text()) if out.exists() else config

            base = dict(rootfs="test:disk", ostype="debian", unprivileged=1,
                        features="fuse=1,nesting=0", dev0="/dev/test",
                        snapshots={"old": {"features": "nesting=0"}},
                        lxc=[["lxc.uts.name", "sample"]])
            change(base, "apply", busy=True, fail=True)
            change(dict(base, lxc=[["lxc.idmap", "custom"]]), "apply", fail=True)
            change(dict(base, pending={"cores": 8}), "apply", fail=True)
            change(dict(base, dev1="/dev/binder"), "apply", fail=True)
            self.assertEqual(change(base, "check"), base)
            self.assertFalse(out.exists())
            edited = change(base, "apply", "renderD128")
            self.assertEqual(edited["features"], "fuse=1,nesting=1,keyctl=1")
            self.assertIn("renderD128", edited["dev1"])
            self.assertEqual(edited["lxc"][-1], ["lxc.include", "/run/maa-ezgui-binder-221.conf"])
            self.assertEqual(change(edited, "apply", "renderD128"), edited)
            change(dict(edited, features="changed"), "undo", fail=True)
            change(dict(edited, rootfs="replacement"), "undo", fail=True)
            self.assertEqual(change(edited, "undo"), base)


class LedgerTests(unittest.TestCase):
    """Use the shipped recorder and rollback reader, remapping only host boundaries."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = base = Path(tmp.name)
        self.root = base / "opt/maa-ezgui"
        self.state = self.root / "install-state"
        self.helper = self.root / "helpers/docker"
        self.cli = base / "usr/local/bin/maa-ezgui"
        self.unit = base / "etc/systemd/system/maa-ezgui.service"
        self.stack = base / "srv/stacks/redroid"
        self.log = base / "calls"
        for path in (self.helper, self.cli, self.unit, self.stack / "data/game",
                     base / "var/lib/maa-ezgui/panel.db", base / "etc/maa-ezgui/environment"):
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("before")
            path.chmod(0o640)
        for folder in base.rglob("*"):
            if folder.is_dir():
                folder.chmod(0o755)
        (self.root / "deploy.lock").touch(mode=0o600)
        systemctl = base / "systemctl"
        systemctl.write_text('#!/bin/bash\necho "$*" >> calls\n[[ $* != is-* ]]\n')
        systemctl.chmod(0o755)
        script = (HERE / "bootstrap-rollback.sh").read_text()
        script = re.sub(r'(?<=Path\(")/', str(base) + "/", script)
        script = script.replace("! -d /opt/", f"! -d {base}/opt/")
        script = script.replace("EUID == 0", "1").replace("info.st_uid or", "info.st_uid != os.getuid() or")
        script = script.replace("st_uid == 0", "st_uid == os.getuid()")
        script = script.replace("if os.path.lexists(folder):",
                                "if Path.cwd() in folder.parents and os.path.lexists(folder):")
        script = script.replace("export PATH=/usr", f"export PATH={base}:/usr")
        (base / "rollback.sh").write_text(script)

    def invoke(self, *args, fail=False):
        result = subprocess.run(["bash", "rollback.sh", *args], cwd=self.base, capture_output=True, text=True,
                                env={"PATH": f"{self.base}:/usr/bin:/bin"})
        self.assertEqual(result.returncode != 0, fail, result.stderr)
        return result.stdout + result.stderr

    def ledger(self, *args):
        subprocess.run(["bash", "-eu", "-c", 'source ./rollback.sh; install_ledger "$@"', "test", *args],
                       cwd=self.base, check=True, env={"PATH": f"{self.base}:/usr/bin:/bin"})

    def replace(self, path, symlink=False):
        staged = self.base / "staged"
        if symlink:
            staged.symlink_to("current/maa-ezgui")
        else:
            staged.write_text("installed")
            staged.chmod(0o644)
        self.ledger("replace", path, staged)

    def test_install_restore_and_reinstall(self):
        self.assertIn("没有安装记录", self.invoke("--yes"))
        self.assertFalse(self.log.exists())
        for _ in range(2):
            self.ledger("begin")
            self.assertEqual(self.state.stat().st_mode & 0o777, 0o700)
            self.replace(self.helper)
            self.replace(self.unit)
            self.replace(self.cli, symlink=True)
            self.replace(self.stack / ".env")
            self.replace(self.stack / "docker-compose.yml")
            self.ledger("begin")  # Installer retries must keep the first baseline.
            self.log.write_text("")
            self.assertIn("停止", self.invoke("--dry-run"))
            self.assertTrue(self.cli.is_symlink())
            self.assertEqual(self.log.read_text(), "")
            self.invoke("--yes")
            self.assertIn("disable --now maa-ezgui.service", self.log.read_text())
            self.assertNotIn("binder", self.log.read_text())
            self.assertFalse(self.state.exists())
            self.assertFalse((self.stack / ".env").exists())
            self.assertFalse((self.stack / "docker-compose.yml").exists())
            for path in (self.helper, self.cli, self.unit, self.stack / "data/game",
                         self.base / "var/lib/maa-ezgui/panel.db", self.base / "etc/maa-ezgui/environment"):
                self.assertEqual(path.read_text(), "before")
                self.assertEqual(path.stat().st_mode & 0o777, 0o640)
            self.assertIn("没有安装记录", self.invoke("--yes"))

    def test_restore_preexisting_service_and_remove_new_binder(self):
        (self.base / "systemctl").write_text(
            '#!/bin/bash\necho "$*" >> calls\n[[ $* != is-* || $* == *" maa-ezgui.service" ]]\n')
        binder_unit = self.unit.with_name("maa-ezgui-binder.service")
        sudoers = self.base / "etc/sudoers.d/maa-ezgui"
        sudoers.parent.mkdir(mode=0o755)
        sudoers.write_text("prior rule")
        sudoers.chmod(0o440)
        self.ledger("begin")
        for path in (self.unit, binder_unit, sudoers):
            self.replace(path)
        self.log.write_text("")
        self.invoke("--yes")
        self.assertEqual(self.unit.read_text(), "before")
        self.assertFalse(binder_unit.exists())
        self.assertEqual(sudoers.read_text(), "prior rule")
        self.assertEqual(sudoers.stat().st_mode & 0o777, 0o440)
        self.assertEqual(self.log.read_text().splitlines(), [
            "disable --now maa-ezgui.service", "disable --now maa-ezgui-binder.service",
            "daemon-reload", "enable maa-ezgui.service", "start maa-ezgui.service",
        ])

    def test_modified_files_and_ledger_fail_closed(self):
        self.ledger("begin")
        self.replace(self.unit)
        self.replace(self.helper)
        self.log.write_text("")
        self.helper.write_text("my changes")
        self.assertIn(str(self.helper), self.invoke("--yes", fail=True))
        self.assertEqual(self.helper.read_text(), "my changes")
        self.assertEqual(self.unit.read_text(), "installed")
        self.helper.write_text("installed")
        self.helper.chmod(0o666)
        self.assertIn("冲突", self.invoke("--yes", fail=True))
        self.helper.chmod(0o644)
        with (self.root / "deploy.lock").open() as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            self.assertIn("正在运行", self.invoke("--yes", fail=True))
        next(self.state.glob("*.orig")).write_text("corrupt")
        self.assertIn("备份不匹配", self.invoke("--yes", fail=True))
        (self.state / "ledger.json").write_text("corrupt")
        self.assertIn("校验失败", self.invoke("--yes", fail=True))
        self.assertEqual(self.log.read_text(), "")

    def test_interrupted_install_before_and_after_rename(self):
        script = self.base / "rollback.sh"
        original = script.read_text()
        for point in ("os.replace(staged, path)", 'record["after"] = record.pop("pending")'):
            self.ledger("begin")
            script.write_text(original.replace("    " + point, "    sys.exit(0)\n    " + point, 1))
            self.replace(self.helper)
            script.write_text(original)
            (self.base / "staged").unlink(missing_ok=True)
            self.invoke("--yes")
            self.assertEqual(self.helper.read_text(), "before")
            self.assertFalse(self.state.exists())


class PVERollbackTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = base = Path(tmp.name)
        self.conf = base / "etc/pve/lxc/221.conf"
        self.state = base / "var/lib/maa-ezgui-pve/221"
        self.ct = base / "var/lib/lxc/221"
        self.lock = base / "run/maa-ezgui-setup-221.lock"
        self.service = base / "etc/systemd/system/maa-ezgui-binder-221.service"
        self.drop = self.service.parent / "pve-container@221.service.d/50-maa-ezgui.conf"
        for folder in (self.conf.parent, self.ct, self.lock.parent, self.drop.parent, base / "dev"):
            folder.mkdir(parents=True, exist_ok=True)
            folder.chmod(0o755)
        self.token = "maa-ezgui-01234567-0123-4567-89ab-0123456789ab"
        self.original = dict(ostype="debian", hostname="test", rootfs="store:disk",
                             description=self.token, unprivileged=0)
        self.conf.write_text(json.dumps(self.original))
        (base / "pve-rollback.sh").write_text((HERE / "pve-rollback.sh").read_text())
        # Stub all PVE and systemd entry points. Do not introduce test variables
        # or overridable privileged paths in the shipped scripts.
        source = PVE.read_text()
        source = source[:source.index("((EUID == 0))")] + """
pct() {
  case $1 in
    status) echo "status: ${STATUS:-stopped}" ;;
    destroy) [[ $2 == 221 ]]; echo destroyed >> calls; rm "$conf" ;;
    *) exit 1 ;;
  esac
}
systemctl() { echo "$*" >> calls; }
umount() { exit 1; }
pvesh() { [[ ! -f $conf ]]; }
stat() {
  case $2 in
    %u) echo 0 ;;
    %u:%g:%a) echo 0:0:644 ;;
    *) command stat "$@" ;;
  esac
}
""" + source[source.index("if ((!dry)); then\n  exec 9>>"):]
        source = source.replace("$EUID != 0", "0 != 0")
        source = source.replace("-MPVE::LXC -MPVE::LXC::Config -MPVE::Cluster", "-I. -MFake")
        source = source.replace("or info.st_uid or", "or info.st_uid != os.getuid() or")
        source = source.replace('Path("/proc/self/mountinfo")', 'Path("mounts")')
        source = re.sub(r"/(var/lib|etc/pve|etc/systemd|run/maa-ezgui|dev/maa-ezgui)", str(base) + r"/\1", source)
        (base / "mounts").touch()
        (base / "pve-setup.sh").write_text(source)
        (base / "Fake.pm").write_text("""
use JSON::PP;
sub PVE::Cluster::cfs_update {}
sub PVE::LXC::check_running { 0 }
sub PVE::LXC::Config::check_lock {}
sub PVE::LXC::Config::lock_config { $_[2]->() }
sub PVE::LXC::Config::load_config {
    open my $fh, '<', 'etc/pve/lxc/221.conf' or die $!;
    return decode_json(do {local $/; <$fh>});
}
sub PVE::LXC::Config::write_config {
    open my $fh, '>', 'etc/pve/lxc/221.conf' or die $!;
    print $fh encode_json($_[2]);
}
1;
""")
        self.source = source

    def adapt(self, created=True, partial=False):
        self.state.mkdir(mode=0o700, parents=True)
        self.state.parent.chmod(0o700)
        (self.state / "original.conf").write_bytes(self.conf.read_bytes())
        (self.state / "binder.py").write_text("test")
        for path, key in ((self.service, "service"), (self.drop, "drop-in")):
            path.write_text(key)
            (self.state / key).write_text(key)
        block = self.source[self.source.index("configure() {"):self.source.index("# Old transactions")]
        action = "plan" if partial else "plan >/dev/null\nconfigure apply"
        script = f'id=221 state={self.state} gpu="" purge=0 token={self.token if created else ""}\n'
        script += block + f'configure {action} >/dev/null\nstate_digest >"$state/checksum"'
        subprocess.run(["bash", "-eu", "-c", script], cwd=self.base, check=True)
        record = json.loads((self.state / "change.json").read_text())
        self.assertEqual(record["created_by"], "pve-setup" if created else "existing")
        self.assertEqual(record["after"], "nesting=1,keyctl=1" if self.original["unprivileged"] else "nesting=1")

    def rollback(self, *args, answer="", fail=False, status="stopped"):
        result = subprocess.run(["bash", "pve-rollback.sh", "--ctid", "221", "--yes", *args],
                                input=answer, cwd=self.base, text=True, capture_output=True, env={"STATUS": status})
        self.assertEqual(result.returncode != 0, fail, result.stderr)
        return result.stdout + result.stderr

    def test_missing_record_stopped_lock_and_conflicts(self):
        self.assertIn("冲突", self.rollback("--dry-run"))
        self.assertFalse(self.lock.exists())
        self.rollback("--purge-ct", answer="221\n", fail=True)
        self.assertTrue(self.conf.exists())
        self.adapt()
        with self.lock.open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            self.assertIn("正在配置", self.rollback(fail=True))
            self.assertEqual(self.lock.stat().st_ino, os.fstat(lock.fileno()).st_ino)
        self.rollback(status="running", fail=True)
        self.service.write_text("edited")
        self.assertIn("冲突", self.rollback(fail=True))
        self.assertTrue(self.drop.exists())
        self.assertEqual(self.service.read_text(), "edited")
        self.service.write_text("service")
        config = json.loads(self.conf.read_text())
        self.conf.write_text(json.dumps(dict(config, rootfs="local-lvm:vm-999-disk-0")))
        self.rollback("--purge-ct", answer="221\n", fail=True)
        self.conf.write_text(json.dumps(config))
        (self.state / "original.conf").write_text("changed")
        self.assertIn("冲突", self.rollback(fail=True))
        self.assertTrue(self.service.exists())
        self.assertFalse((self.base / "calls").exists())

    def test_existing_cannot_purge_and_interruption(self):
        self.adapt(created=False, partial=True)
        self.rollback("--purge-ct", answer="221\n", fail=True)
        self.assertTrue(self.service.exists())
        self.rollback()
        self.assertFalse(self.service.exists())
        self.assertFalse(self.drop.exists())
        self.assertEqual(json.loads(self.conf.read_text()), self.original)
        self.rollback()
        self.assertTrue(self.ct.exists())

    def test_historical_unprivileged_record(self):
        self.original["unprivileged"] = 1
        self.conf.write_text(json.dumps(self.original))
        self.adapt(created=False)
        change = self.state / "change.json"
        data = json.loads(change.read_text())
        for field in ("created_by", "token", "ctid", "hostname", "fingerprint"):
            del data[field]
        change.write_text(json.dumps(data))
        (self.state / "checksum").unlink()
        self.rollback("--purge-ct", answer="221\n", fail=True)
        subprocess.run(["bash", "pve-setup.sh", "--rollback", "--ctid", "221", "--yes"],
                       cwd=self.base, capture_output=True, check=True)
        restored = json.loads(self.conf.read_text())
        self.assertEqual(restored["unprivileged"], 1)
        self.assertNotIn("features", restored)
        self.assertFalse(restored.get("lxc"))

    def test_purge_confirmation_and_known_leftovers(self):
        self.adapt()
        other = self.ct.with_name("222")
        other.mkdir()
        for name in ("rules.seccomp", "unknown", ".pve-staged-mounts"):
            (self.ct / name).write_text("keep")
        (self.ct / "passthrough").mkdir()
        self.assertIn("预演", self.rollback("--purge-ct", "--dry-run"))
        self.rollback("--purge-ct", fail=True)
        self.rollback("--purge-ct", answer="222\n", fail=True)
        self.assertTrue(self.conf.exists())
        self.assertTrue(self.service.exists())
        report = self.rollback("--purge-ct", answer="221\n")
        self.assertIn("unknown", report)
        self.assertFalse(self.conf.exists())
        self.assertEqual(sorted(p.name for p in self.ct.iterdir()), [".pve-staged-mounts", "unknown"])
        self.assertTrue(other.exists())
        self.assertEqual((self.base / "calls").read_text().splitlines(), ["daemon-reload", "destroyed"])
        self.rollback()

    def test_active_mount_preserves_directory(self):
        self.adapt()
        rules = self.ct / "rules.seccomp"
        rules.touch()
        (self.base / "mounts").write_text(f"1 2 0:1 / {self.ct}/nested rw - tmpfs tmpfs rw\n")
        self.assertIn("活动挂载", self.rollback("--purge-ct", answer="221\n", fail=True))
        self.assertTrue(rules.exists())
        (self.base / "mounts").write_text("")
        self.rollback("--purge-ct")
        self.assertFalse(self.ct.exists())
        self.assertEqual((self.base / "calls").read_text().count("destroyed"), 1)

    def test_clean_purge_reuse_id(self):
        self.adapt()
        self.rollback("--purge-ct", answer="221\n")
        self.assertFalse(self.ct.exists())
        self.assertFalse(self.state.exists())
        self.ct.mkdir(mode=0o755)
        self.conf.write_text(json.dumps(self.original))
        self.adapt(created=False)
        self.rollback("--purge-ct", answer="221\n", fail=True)
        self.rollback()
        self.assertTrue(self.ct.exists())


if __name__ == "__main__":
    unittest.main()

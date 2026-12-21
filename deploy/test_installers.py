"""Offline checks. Never invoke pct, systemctl, apt or a real mount."""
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
id=221 hostname=maa-test volume=template cores=4 memory=6144 storage=local-lvm disk=40 bridge=vmbr0
pct() { [[ $4 == --hostname && $5 == maa-test ]]; umask; mkdir ct; }
"""
        with tempfile.TemporaryDirectory() as folder:
            masks = subprocess.check_output(["bash", "-c", stub + create + "umask"],
                                            cwd=folder, text=True)
            self.assertEqual(masks.splitlines(), ["0022", "0077"])
            self.assertEqual((Path(folder) / "ct").stat().st_mode & 0o777, 0o755)

    def test_plans(self):
        for args, expected in [
            ([], "非特权"),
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
        plan += source[source.index("choose_step()"):source.index("echo '2. Base dependencies")]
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

    def test_maa_partial_install(self):
        source = (HERE / "bootstrap.sh").read_text()
        self.assertEqual(source.count("maa --batch install --force stable --test-time 0"), 2)
        check = source[source.index("maa_data_ready()"):source.index("# Match the restricted helper")]
        with tempfile.TemporaryDirectory() as folder:
            data = Path(folder)
            check = check.replace("/usr/local/bin/maa", "./maa").replace("/var/lib/maa-ezgui/maa", "./managed")
            script = 'set -eu; prepare_maa=1; data=.; prepare_cli() { echo retry; }; ' + check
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
        address = source[source.index("panel_address() {"):source.index("if ((doctor)); then")]
        finish = source[source.index("if [[ ! -d /usr/local/bin ]]"):]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "bin").mkdir()
            (root / "environment").write_text("MAA_EZGUI_LISTEN=:9123")
            script = """
set -eu
root=$PWD
chown() { [[ $1 == -h && $2 == root:root ]]; }
systemctl() { :; }
curl() { echo "$@" >&2; echo 200; }
""" + address.replace("/etc/maa-ezgui/environment", "./environment") + finish.replace("/usr/local/bin", "./bin")
            for _ in range(2):
                result = subprocess.run(["bash", "-c", script], text=True, cwd=tmp,
                                        capture_output=True, check=True, timeout=3)
                self.assertIn("http://127.0.0.1:9123/health/ready", result.stderr)
                self.assertEqual((root / "bin/maa-ezgui").readlink(), root / "current/maa-ezgui")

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


if __name__ == "__main__":
    unittest.main()

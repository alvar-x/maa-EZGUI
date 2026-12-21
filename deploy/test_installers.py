"""Offline checks. Never invoke pct, systemctl, apt or a real mount."""
import importlib.util
import json
import os
from pathlib import Path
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
            ["--disk", "0"], ["--bridge", "br,tag=1"], ["--storage", "a:b"],
        ]:
            result = subprocess.run(["bash", PVE, "--dry-run", *args], capture_output=True)
            self.assertNotEqual(result.returncode, 0, args)

    def test_resource_prompts(self):
        # Stop before any host checks or writes, even when run as root on PVE.
        plan, marker, _ = PVE.read_text().partition("((EUID == 0))")
        self.assertTrue(marker)
        for args, answers, expected in [
            (["--create"], "yes\nY\n\n", "4 核 / 6144 MiB / 40 GiB"),
            ([], "\n0\n2\n4G\n4096\n30\n", "2 核 / 4096 MiB / 30 GiB"),
            (["--create", "--memory", "8192"], "6\n50\n", "6 核 / 8192 MiB / 50 GiB"),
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

    def test_deploy_health_bypasses_proxy(self):
        source = (HERE / "deploy.sh").read_text()
        health = source[source.index("health(){"):source.index('switch_link "$target" current')]
        script = """
set -eu
local_only=0
systemctl() { :; }
curl() { echo "$@" >&2; }
""" + health + "health"
        result = subprocess.run(["bash", "-c", script], capture_output=True, text=True, check=True)
        calls = result.stderr.splitlines()
        self.assertEqual(len(calls), 2)
        for call, probe in zip(calls, ("live", "ready")):
            self.assertTrue(call.startswith("-q --noproxy * "))
            self.assertIn("http://127.0.0.1:8088/health/" + probe, call)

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

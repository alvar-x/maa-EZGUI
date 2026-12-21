"""Exercise the shipped helper in an isolated tree without sudo or systemd."""
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class PanelUpdateHelperTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = root = Path(temp.name)
        self.stage = root / "state/updates/panel/v2"
        self.stage.mkdir(parents=True)
        old = root / "releases/v1"
        old.mkdir(parents=True)
        (root / "current").symlink_to("releases/v1")
        (root / "environment").write_text('MAA_EZGUI_LISTEN="0.0.0.0:9090"\n')
        (old / "maa-ezgui").touch(mode=0o755)
        binary = b"\x7fELFpayload"
        (self.stage / "maa-ezgui").write_bytes(binary)
        (self.stage / "maa-ezgui.sha256").write_text(
            hashlib.sha256(binary).hexdigest() + "  maa-ezgui\n")
        source = Path(__file__).with_name("maa-ezgui-panel-update-helper.sh").read_text()
        source = (source.replace("/opt/maa-ezgui", str(root))
                  .replace("/var/lib/maa-ezgui", str(root / "state"))
                  .replace("/etc/maa-ezgui/environment", str(root / "environment"))
                  .replace("(( EUID == 0 )) || exit 77", ":")
                  .replace("chown root:root", ":")
                  .replace("systemd-run --unit", f"{root}/systemd-run --unit")
                  .replace("/usr/bin/systemctl", str(root / "systemctl"))
                  .replace("/usr/bin/curl", str(root / "curl"))
                  .replace("time.sleep(1)", "pass"))
        self.helper = root / "helper"
        self.helper.write_text(source)
        self.script("systemd-run", """[[ $1 == --unit=maa-ezgui-self-update-restart ]]
[[ $7 == -c ]]
printf '%s' "$8" > worker
printf '%s\\n' "$9" "${10}" "${11}" > args
""")
        self.script("systemctl", 'echo "$@" >> restarts')
        self.script("curl", """[[ $* == *"--noproxy *"* && $* == *"127.0.0.1:9090/health/ready" ]]
cat response""")

    def script(self, name, body):
        path = self.root / name
        path.write_text("#!/bin/bash\nset -eu\n" + body + "\n")
        path.chmod(0o755)

    def run_helper(self, *args):
        return subprocess.run(["bash", self.helper, *args], cwd=self.root,
                              capture_output=True, timeout=5)

    def reject(self, *args):
        result = self.run_helper(*args)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(os.readlink(self.root / "current"), "releases/v1")
        self.assertFalse((self.root / "worker").exists())
        self.assertFalse((self.root / "releases/v2").exists())

    def test_arguments(self):
        for args in [(), ("apply",), ("shell", "v2"), ("apply", "v2", "extra")]:
            self.reject(*args)
        for version in ["", "../v2", ".hidden", "-opt", "a b", "v2\n", "x"*65]:
            self.assertEqual(self.run_helper("apply", version).returncode, 64)

    def test_links(self):
        for path in (self.stage / "maa-ezgui", self.stage / "maa-ezgui.sha256", self.stage):
            other = path.with_name("other")
            path.rename(other)
            path.symlink_to(other)
            self.reject("apply", "v2")
            path.unlink()
            other.rename(path)
        os.link(self.stage / "maa-ezgui", self.stage / "second")
        self.reject("apply", "v2")

    def test_checksum(self):
        for value in ("0"*64 + "  maa-ezgui\n", "0"*64 + "  /etc/passwd\n", ""):
            (self.stage / "maa-ezgui.sha256").write_text(value)
            self.reject("apply", "v2")

    def test_dispatch_failure_restores_link(self):
        self.script("systemd-run", "exit 1")
        self.assertNotEqual(self.run_helper("apply", "v2").returncode, 0)
        self.assertEqual(os.readlink(self.root / "current"), "releases/v1")

    def check_restart(self, version):
        result = self.run_helper("apply", "v2")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(os.readlink(self.root / "previous"), "releases/v1")
        self.assertEqual(os.readlink(self.root / "current"), "releases/v2")
        self.assertEqual((self.root / "current/maa-ezgui").stat().st_mode & 0o777, 0o755)
        (self.root / "response").write_text('{"status":"ready","version":"' + version + '"}')
        args = (self.root / "args").read_text().splitlines()
        self.assertEqual(args, ["v2", "9090", "releases/v1"])
        worker = subprocess.run(["python3", "-I", "-B", "worker", *args],
                                cwd=self.root, capture_output=True, timeout=5)
        self.assertEqual(worker.returncode == 0, version == "v2", worker.stderr)
        self.assertEqual(os.readlink(self.root / "current"), "releases/" + version)
        self.assertEqual((self.root / "restarts").read_text().splitlines(),
                         ["restart maa-ezgui.service"] * (1 if version == "v2" else 2))

    def test_restart(self):
        self.check_restart("v2")

    def test_wrong_version_rolls_back(self):
        self.check_restart("v1")


if __name__ == "__main__":
    unittest.main()

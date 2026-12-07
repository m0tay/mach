import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).parent
GUARD = ROOT / "machine_guard.py"


class MachineGuardTest(unittest.TestCase):
    def test_snapshot_and_verify_detect_metadata_change(self):
        with tempfile.TemporaryDirectory() as temp:
            home = Path(temp) / "home"
            fixtures = Path(temp) / "fixtures"
            (home / ".mach").mkdir(parents=True)
            (home / ".mach" / "config.yaml").write_text("one")
            fixtures.mkdir()
            (fixtures / "resolver").mkdir()
            (fixtures / "ps").write_text(" PID COMM\n 1 machd\n")
            for name in ("com.machvm.go.controller", "com.machvm.go.menu"):
                (fixtures / ("launchctl-" + name)).write_text("state = running\npid = 12\n")
            output = Path(temp) / "guard.json"
            command = [sys.executable, str(GUARD), "snapshot", str(output), "--home", str(home), "--fixtures", str(fixtures)]
            self.assertEqual(subprocess.run(command, check=False, capture_output=True).returncode, 0)
            self.assertEqual(subprocess.run([sys.executable, str(GUARD), "verify", str(output), "--home", str(home), "--fixtures", str(fixtures)], check=False, capture_output=True).returncode, 0)
            (home / ".mach" / "config.yaml").write_text("two")
            self.assertEqual(subprocess.run([sys.executable, str(GUARD), "verify", str(output), "--home", str(home), "--fixtures", str(fixtures)], check=False, capture_output=True).returncode, 1)

    def test_missing_paths_are_recorded(self):
        with tempfile.TemporaryDirectory() as temp:
            home = Path(temp) / "home"
            output = Path(temp) / "guard.json"
            self.assertEqual(subprocess.run([sys.executable, str(GUARD), "snapshot", str(output), "--home", str(home), "--fixtures", temp], check=False, capture_output=True).returncode, 0)
            data = json.loads(output.read_text())
            self.assertTrue(data["mach"]["missing"])
            self.assertTrue(data["kube_config"]["missing"])

    def test_diff_names_changed_file(self):
        sys.path.insert(0, str(ROOT))
        import machine_guard
        before = {"mach": {"files": [{"path": "a.yaml", "size": 1}]}, "processes": [{"pid": "7", "comm": "machd"}]}
        after = {"mach": {"files": [{"path": "a.yaml", "size": 2}]}, "processes": []}
        lines = machine_guard.diff(before, after)
        self.assertIn("changed  mach/files[a.yaml]/size: 1 -> 2", lines)
        self.assertTrue(any(line.startswith("removed  processes[7]") for line in lines))

    def test_touch_with_same_content_is_not_a_change(self):
        sys.path.insert(0, str(ROOT))
        import machine_guard
        before = {"mach": {"files": [{"path": "a.yaml", "mtime_ns": 1, "sha256": "x"}, {"path": "big", "mtime_ns": 1}]}}
        after = {"mach": {"files": [{"path": "a.yaml", "mtime_ns": 2, "sha256": "x"}, {"path": "big", "mtime_ns": 2}]}}
        self.assertEqual(machine_guard.diff(before, after), ["changed  mach/files[big]/mtime_ns: 1 -> 2"])

    def test_efi_vars_are_runtime_state(self):
        with tempfile.TemporaryDirectory() as temp:
            home = Path(temp) / "home"
            (home / ".mach" / "machines" / "vm").mkdir(parents=True)
            (home / ".mach" / "machines" / "vm" / "efi_vars.bin").write_bytes(b"x")
            sys.path.insert(0, str(ROOT))
            import machine_guard
            self.assertEqual(machine_guard._tree(home / ".mach", exclude=True), {"files": []})


if __name__ == "__main__":
    unittest.main()

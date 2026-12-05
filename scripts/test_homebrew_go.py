from __future__ import annotations

import hashlib
import io
import pathlib
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import check_go_release_archive as checker
import homebrew_go

URL = "https://example.invalid/mach-1.2.3-aarch64-apple-darwin.tar.gz"


class HomebrewGoTest(unittest.TestCase):
    def setUp(self):
        self.dir = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)

    def archive(self, broken=False) -> pathlib.Path:
        path = self.dir / "mach.tar.gz"
        entries = {name: b"content" for name in checker.REQUIRED_FILES}
        entries["machd"] = b"\xcf\xfa\xed\xfehost"
        entries["mach-agent"] = b"\x7fELFagent"
        entries["assets/icon.png"] = b"png"
        if broken:
            del entries["mach-agent"]
        with tarfile.open(path, "w:gz") as tar:
            for name, data in entries.items():
                info = tarfile.TarInfo(name)
                info.size = len(data)
                info.mode = 0o755 if name in ("machd", "mach-agent") else 0o644
                tar.addfile(info, io.BytesIO(data))
            for name, target in checker.REQUIRED_LINKS.items():
                info = tarfile.TarInfo(name)
                info.type = tarfile.SYMTYPE
                info.linkname = target
                tar.addfile(info)
        return path

    def run_render(self, archive):
        formula, cask = self.dir / "mach.rb", self.dir / "cask.rb"
        code = homebrew_go.main([
            "render", "--archive", str(archive), "--version", "1.2.3",
            "--url", URL, "--formula", str(formula), "--cask", str(cask),
        ])
        return code, formula, cask

    def test_renders_both_definitions(self):
        archive = self.archive()
        code, formula, cask = self.run_render(archive)
        self.assertEqual(code, 0)
        sha = hashlib.sha256(archive.read_bytes()).hexdigest()
        f, c = formula.read_text(), cask.read_text()
        for text in (f, c):
            self.assertIn(f'sha256 "{sha}"', text)
            self.assertIn(f'"{URL}"', text)
            self.assertNotRegex(text, r"@[A-Z]+@")
            self.assertNotIn("pkill", text)
            self.assertNotIn("machctl init", text)
        self.assertIn('libexec.install "machd", "mach-agent"', f)
        self.assertIn('bin.install_symlink libexec/"machd" => "mach"', f)
        self.assertIn('bin.install_symlink libexec/"machd" => "machctl"', f)
        self.assertIn('libexec/"machd"', f.split("codesign")[1])
        self.assertIn('pkgshare/"entitlements.plist"', f.split("codesign")[1])
        self.assertLess(f.index('"-cr"'), f.index("libexec.install"))
        self.assertIn("machctl system install", f)
        self.assertIn('machctl version', f)
        self.assertNotIn("post_install", f)
        self.assertIn('binary "mach"', c)
        self.assertIn('binary "machctl"', c)
        self.assertIn("{{staged_path}}/machd", c)
        self.assertIn('args:         ["system", "uninstall"]', c)
        self.assertIn("must_succeed: false", c)
        self.assertIn('"~/.mach"', c)
        self.assertIn('"~/Mach"', c)

    def test_rejects_broken_archive(self):
        code, formula, cask = self.run_render(self.archive(broken=True))
        self.assertEqual(code, 1)
        self.assertFalse(formula.exists() or cask.exists())

    def test_rejects_bad_version(self):
        with self.assertRaises(ValueError):
            homebrew_go.render(self.archive(), "1.2", URL)

    @unittest.skipUnless(shutil.which("ruby"), "ruby unavailable")
    def test_ruby_syntax(self):
        _, formula, cask = self.run_render(self.archive())
        for path in (formula, cask):
            subprocess.run(["ruby", "-c", str(path)], check=True, capture_output=True)


if __name__ == "__main__":
    unittest.main()

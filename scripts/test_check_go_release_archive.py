from __future__ import annotations

import io
import pathlib
import sys
import tarfile
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import check_go_release_archive as checker


class ArchiveCheckTest(unittest.TestCase):
    def archive(self, mutate=None) -> pathlib.Path:
        temporary = tempfile.NamedTemporaryFile(suffix=".tar.gz", delete=False)
        temporary.close()
        path = pathlib.Path(temporary.name)
        entries = {
            name: (b"content", 0o644) for name in checker.REQUIRED_FILES
        }
        entries["machd"] = (b"\xcf\xfa\xed\xfehost", 0o755)
        entries["mach-agent"] = (b"\x7fELFagent", 0o755)
        entries["assets/icon.png"] = (b"png", 0o644)
        links = dict(checker.REQUIRED_LINKS)
        if mutate is not None:
            mutate(entries, links)
        with tarfile.open(path, "w:gz") as archive:
            for name, (data, mode) in entries.items():
                info = tarfile.TarInfo(name)
                info.size = len(data)
                info.mode = mode
                archive.addfile(info, io.BytesIO(data))
            for name, target in links.items():
                info = tarfile.TarInfo(name)
                info.type = tarfile.SYMTYPE
                info.linkname = target
                info.mode = 0o777
                archive.addfile(info)
        self.addCleanup(path.unlink)
        return path

    def test_accepts_complete_go_archive(self):
        checker.validate_archive(self.archive())

    def test_rejects_missing_agent(self):
        path = self.archive(lambda entries, _: entries.pop("mach-agent"))
        with self.assertRaisesRegex(checker.ArchiveError, "missing required.*mach-agent"):
            checker.validate_archive(path)

    def test_rejects_wrong_multicall_link(self):
        path = self.archive(lambda _, links: links.__setitem__("mach", "/tmp/machd"))
        with self.assertRaisesRegex(checker.ArchiveError, "relative symlink"):
            checker.validate_archive(path)

    def test_rejects_wrong_binary_formats(self):
        path = self.archive(lambda entries, _: entries.__setitem__("machd", (b"rust", 0o755)))
        with self.assertRaisesRegex(checker.ArchiveError, "Mach-O"):
            checker.validate_archive(path)


if __name__ == "__main__":
    unittest.main()

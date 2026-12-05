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
    def archive(self, mutate=None, extra_members=()) -> pathlib.Path:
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
            for info, data in extra_members:
                if data is None:
                    archive.addfile(info)
                else:
                    info.size = len(data)
                    archive.addfile(info, io.BytesIO(data))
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
        path = self.archive(lambda entries, _: entries.__setitem__("machd", (b"invalid", 0o755)))
        with self.assertRaisesRegex(checker.ArchiveError, "Mach-O"):
            checker.validate_archive(path)

    def test_rejects_wrong_agent_format(self):
        path = self.archive(
            lambda entries, _: entries.__setitem__("mach-agent", (b"Mach-O", 0o755))
        )
        with self.assertRaisesRegex(checker.ArchiveError, "Linux ELF"):
            checker.validate_archive(path)

    def test_rejects_non_executable_binary(self):
        path = self.archive(
            lambda entries, _: entries.__setitem__(
                "machd", (entries["machd"][0], 0o644)
            )
        )
        with self.assertRaisesRegex(checker.ArchiveError, "machd must be executable"):
            checker.validate_archive(path)

    def test_rejects_empty_required_file(self):
        path = self.archive(
            lambda entries, _: entries.__setitem__("entitlements.plist", (b"", 0o644))
        )
        with self.assertRaisesRegex(checker.ArchiveError, "nonempty regular file"):
            checker.validate_archive(path)

    def test_rejects_archive_without_regular_asset(self):
        path = self.archive(lambda entries, _: entries.pop("assets/icon.png"))
        with self.assertRaisesRegex(checker.ArchiveError, "contains no assets"):
            checker.validate_archive(path)

    def test_rejects_path_traversal(self):
        info = tarfile.TarInfo("../escape")
        with self.assertRaisesRegex(checker.ArchiveError, "unsafe archive path"):
            checker.validate_archive(self.archive(extra_members=[(info, b"escape")]))

    def test_rejects_duplicate_normalized_path(self):
        info = tarfile.TarInfo("./machd")
        with self.assertRaisesRegex(checker.ArchiveError, "non-canonical archive path"):
            checker.validate_archive(self.archive(extra_members=[(info, b"duplicate")]))

    def test_rejects_normalized_asset_escape(self):
        info = tarfile.TarInfo("assets/../unexpected")
        with self.assertRaisesRegex(checker.ArchiveError, "unsafe archive path"):
            checker.validate_archive(self.archive(extra_members=[(info, b"escape")]))

    def test_rejects_special_archive_entry(self):
        info = tarfile.TarInfo("assets/pipe")
        info.type = tarfile.FIFOTYPE
        with self.assertRaisesRegex(checker.ArchiveError, "unsupported archive entry type"):
            checker.validate_archive(self.archive(extra_members=[(info, None)]))

    def test_rejects_unexpected_symlink(self):
        info = tarfile.TarInfo("assets/external")
        info.type = tarfile.SYMTYPE
        info.linkname = "/tmp/external"
        with self.assertRaisesRegex(checker.ArchiveError, "unexpected archive symlink"):
            checker.validate_archive(self.archive(extra_members=[(info, None)]))

    def test_rejects_corrupt_archive(self):
        temporary = tempfile.NamedTemporaryFile(suffix=".tar.gz", delete=False)
        temporary.write(b"not a gzip archive")
        temporary.close()
        path = pathlib.Path(temporary.name)
        self.addCleanup(path.unlink)
        with self.assertRaisesRegex(checker.ArchiveError, "cannot read release archive"):
            checker.validate_archive(path)


if __name__ == "__main__":
    unittest.main()

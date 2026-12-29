"""Offline tests: python3 -B -m unittest discover -s ops/gcp -p test_release.py."""

import gzip
from io import BytesIO
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import release


JS = "/static/js/main.0123abcd.js"
INDEX = f'<html><script defer src="{JS}"></script></html>'.encode()
FRONT = [("build/index.html", INDEX), ("build" + JS, b"app"), ("build/.well-known/ai.txt", b"ok")]
ELF = b"\x7fELF\x02\x01" + bytes(12) + b"\x3e\x00" + b"fixture"
BACK = [("hihired-api", ELF), ("generate_resume.py", b"fixture"), ("parse_resume.py", b"fixture")]


def archive(entries):
    buf = BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as out:
        for name, content in entries:
            info = tarfile.TarInfo(name)
            if isinstance(content, bytes):
                info.size = len(content)
                out.addfile(info, BytesIO(content))
            else:
                info.type, info.linkname = content
                out.addfile(info)
    buf.seek(0)
    return buf


class Staging(unittest.TestCase):
    def check(self, component, entries, validate=None):
        with tempfile.TemporaryDirectory(dir=Path(__file__).resolve().parent) as tmp:
            dest = release.write_payload(component, archive(entries), Path(tmp))
            if validate:
                validate(dest)

    def test_frontend_normal_and_well_known(self):
        def validate(dest):
            self.assertEqual(INDEX, (dest / "index.html").read_bytes())
            self.assertEqual(b"ok", (dest / ".well-known" / "ai.txt").read_bytes())
            self.assertEqual(JS, release.main_script(dest))
        self.check("frontend", FRONT, validate)

    def test_backend_files_and_persistent_link(self):
        # Windows exFAT does not support symlinks; assert the exact requested target.
        with patch.object(Path, "symlink_to", autospec=True) as link:
            self.check("backend", BACK)
            self.assertEqual("uploads", link.call_args.args[0].name)
            self.assertEqual(release.UPLOADS, link.call_args.args[1])

    def test_outside_or_ambiguous_paths_rejected(self):
        for name in ("other/file", "build/../other", "/tmp/file", "build/a\\b", "build/./index.html"):
            with self.subTest(name=name), self.assertRaises(release.ReleaseError):
                self.check("frontend", FRONT + [(name, b"x")])

    def test_duplicate_and_links_rejected(self):
        with self.assertRaises(release.ReleaseError):
            self.check("frontend", FRONT + [FRONT[0]])
        for kind in (tarfile.SYMTYPE, tarfile.LNKTYPE, tarfile.FIFOTYPE):
            with self.subTest(kind=kind), self.assertRaises(release.ReleaseError):
                self.check("frontend", FRONT + [("build/link", (kind, "index.html"))])

    def test_extra_or_missing_files_rejected(self):
        for component, entries in (("backend", BACK[:-1]), ("backend", BACK+[("extra", b"x")]),
                                    ("frontend", FRONT[:1]), ("frontend", FRONT+[("deployment-info.json", b"{}")])):
            with self.subTest(component=component), self.assertRaises(release.ReleaseError):
                self.check(component, entries)

    def test_archive_limits_and_trailer(self):
        with patch.dict(release.LIMITS, {"frontend": (1, 1, 1)}), self.assertRaises(release.ReleaseError):
            self.check("frontend", FRONT+[("build/large", bytes(release.MIB))])
        raw = gzip.decompress(archive(FRONT).read())
        for invalid in [raw + b"after end", raw[:-1] + b"x"]:
            with tempfile.TemporaryDirectory(dir=Path(__file__).resolve().parent) as tmp, self.assertRaises(release.ReleaseError):
                release.write_payload("frontend", BytesIO(gzip.compress(invalid)), Path(tmp))


@unittest.skipUnless(sys.platform == "linux", "requires Linux renameat2 and directory symlinks")
class AtomicSwitch(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(dir=Path(__file__).resolve().parent)
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name)
        self.active = self.base / "active"
        self.active.mkdir()
        (self.active / "value").write_text("original")
        self.state = self.base / "state"
        self.state.mkdir()

    def candidate(self, value):
        path = self.base / "payload"
        path.mkdir()
        (path / "value").write_text(value)
        return path

    @staticmethod
    def check(_, active):
        if (active / "value").read_text() == "bad":
            raise release.ReleaseError("unhealthy fixture")

    def test_first_install_update_and_real_rollback(self):
        with self.assertRaisesRegex(release.ReleaseError, "previous release restored"):
            release.activate("frontend", self.active, self.state, self.candidate("bad"), self.check)
        self.assertFalse(self.active.is_symlink())
        release.activate("frontend", self.active, self.state, self.candidate("one"), self.check)
        first = self.active.resolve()
        self.assertEqual("original", (next(self.state.glob("original-*")) / "value").read_text())
        self.assertTrue(self.active.is_symlink())
        release.activate("frontend", self.active, self.state, self.candidate("two"), self.check)
        second = self.active.resolve()
        self.assertNotEqual(first, second)
        with self.assertRaisesRegex(release.ReleaseError, "previous release restored"):
            release.activate("frontend", self.active, self.state, self.candidate("bad"), self.check)
        self.assertEqual(second, self.active.resolve())
        self.assertTrue(first.is_dir())
        self.assertFalse(list(self.state.glob("pending-*")))

    def test_interrupted_exchange_recovers_original(self):
        suffix = "0"*20 + "-" + "a"*32
        new = self.state / ("release-" + suffix)
        self.candidate("bad").rename(new)
        slot = self.state / ("pending-" + suffix)
        slot.symlink_to(new)
        release.exchange(self.active, slot)
        release.recover("frontend", self.active, self.state, slot, self.check, release.exchange)
        self.assertEqual("original", (self.active / "value").read_text())
        self.assertFalse(new.exists())
        self.assertFalse(slot.is_symlink())


if __name__ == "__main__":
    unittest.main()

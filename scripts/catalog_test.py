"""Offline checks for the public catalog, observation format and interactive CLI."""
import json
import os
from pathlib import Path
import pty
import select
import subprocess
import tempfile
import termios
import time
import unittest

from community import parse
from health import collect, for_site


class CatalogTest(unittest.TestCase):
    def test_public_pages(self):
        index = Path("index/toy-index.json").read_bytes()
        self.assertEqual(index, Path("site/index.json").read_bytes())
        packages = json.loads(index)["packages"]
        metadata = json.loads(Path("site/catalog.json").read_bytes())["packages"]
        ids = {p["id"] for p in packages}
        self.assertEqual(set(metadata), ids)
        self.assertTrue(any(m["featured"] for m in metadata.values()))
        health = json.loads(Path("site/health.json").read_bytes())
        self.assertEqual(health, for_site(packages, health))
        for lang in ("", "zh-Hans", "zh-Hant"):
            base = Path("site", lang, "packages")
            listing = (base / "index.html").read_text()
            self.assertEqual(listing.count('<li class="pkg"'), len(ids))
            for name in ids:
                self.assertIn(f'href="./p/{name}/"', listing)
                page = (base / "p" / name / "index.html").read_text()
                self.assertIn(f"toy install {name}</code>", page)
                self.assertIn("<h1>" + name + "</h1>", page)
                self.assertIn("template=claim.yml", page)
                self.assertNotRegex(page, r"\{\{\w+\}\}")

    def test_community_events(self):
        issue = {"title": "toy submit: a/b", "body": "### Package\r\n\r\na/b\r\n", "state": "open"}
        request = {"issue": issue}
        self.assertEqual(parse(request), {"kind": "submit", "package": "a/b", "review": "no"})
        self.assertIsNone(parse({"issue": dict(issue, pull_request={})}))
        request["comment"] = {"body": "/toy review a/b"}
        self.assertEqual(parse(request)["review"], "yes")
        for bad in ["a/c", "a/..", "../tool", "a/b;ls", "-a/b", "a/b@v1"]:
            with self.assertRaises(ValueError):
                parse({"issue": dict(issue, title="toy claim: "+bad, body=""), "comment": request["comment"]})
        with self.assertRaises(ValueError):
            parse({"issue": dict(issue, body="### Package\n\na/c")})

    def test_observations(self):
        pkg = {"id": "one/tool", "source": "github:one/tool", "toyfile": "name='tool'"}
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "runtime-ubuntu.tsv").write_text(
                "one/tool\tlinux/amd64\ttested\tv2\t\t\tubuntu24\n"
                "one/tool\tdarwin/arm64\tskip\t\t\t\t\n")
            (root / "runtime-macos.tsv").write_text(
                "one/tool\tdarwin/arm64\tfallback\tv1\tv2\thttps://example.org\tmacos15\n")
            urls = root / "urls-linux.tsv"
            urls.write_text("one/tool\tlinux/amd64\tfailed\tv2\t\t\t\n"
                            "one/tool\tlinux/arm64\tdownload\tv2\t\t\t\n")
            def run():
                return collect([pkg], root, "2026-09-01T00:00:00+00:00", 1)
            report = run()
            samples = report["packages"][pkg["id"]]["platforms"]
            self.assertEqual(samples["linux/amd64"]["status"], "tested")
            self.assertEqual(samples["linux/arm64"]["status"], "download")
            self.assertEqual(samples["darwin/arm64"], {
                "status": "fallback", "tag": "v1", "fallback_from": "v2", "runner": "macos15"})
            self.assertEqual(for_site([dict(pkg, desc="new")], report), report)
            for changed in ([], [dict(pkg, source="github:other/tool")], [dict(pkg, toyfile="")]):
                self.assertEqual(for_site(changed, report)["packages"], {})
            samples["linux/arm64"].update(log="private runner output", issue="untrusted")
            samples["linux/unknown"] = {"status": "invalid"}
            cleaned = for_site([pkg], report)["packages"][pkg["id"]]["platforms"]
            self.assertEqual(cleaned["linux/arm64"], {"status": "download", "tag": "v2"})
            self.assertNotIn("linux/unknown", cleaned)
            for row in ("one/tool\tlinux/arm64\ttested\tv2\t\t\t\n", "malformed row\n"):
                urls.write_text(row)
                with self.assertRaises(ValueError):
                    run()

    def test_explore_terminal(self):
        with tempfile.TemporaryDirectory() as tmp:
            # No dependency on any particular project remaining listed.
            fixture = Path(tmp, "index.json")
            fixture.write_text(json.dumps({"version": 1, "packages": [
                {"id": "sample/rg", "source": "github:sample/rg"},
                {"id": "sample/other", "source": "github:sample/other"}]}))
            url = fixture.as_uri()
            Path(tmp, "config.toml").write_text(f'[[index]]\nname="test"\nurl="{url}"\n')
            for mode in ("escape", "ctrl-c", "sigterm"):
                with self.subTest(mode=mode):
                    self.check_terminal(tmp, mode)
            self.assertFalse(list(Path(tmp, "bin").glob("*")))

    def check_terminal(self, home, mode):
        master, slave = pty.openpty()
        before = termios.tcgetattr(slave)
        child = subprocess.Popen(["./toy", "explore"], stdin=slave, stderr=slave,
                                 stdout=subprocess.DEVNULL, env=dict(os.environ, TOY_HOME=home))

        def expect(needle):
            buf = b""
            end = time.monotonic() + 10
            while needle not in buf:
                if time.monotonic() > end or not select.select([master], [], [], 10)[0]:
                    self.fail((needle, buf[-300:]))
                buf += os.read(master, 65536)
            return buf

        try:
            expect(b"Esc quit")
            os.write(master, b"rg")
            # The two input characters can arrive on separate reads.
            typed = expect(b"Esc quit")
            if b"Search  rg" not in typed:
                typed = expect(b"Esc quit")
            self.assertIn(b"sample/rg", typed)
            os.write(master, b"\rY")
            expect(b"Install? [y/N]")
            os.write(master, b"\x1b[200~y\r\x1b[201~")
            expect(b"Install? [y/N]")
            os.write(master, b"n")
            expect(b"Esc quit")
            if mode == "sigterm":
                child.terminate()
            else:
                os.write(master, b"\x1b" if mode == "escape" else b"\x03")
            expect(b"\x1b[?1049l")
            self.assertEqual(child.wait(timeout=5), 130 if mode == "sigterm" else 0)
            after = termios.tcgetattr(slave)
            # macOS may mark input pending when canonical mode is restored.
            for flags in (before, after):
                flags[3] &= ~getattr(termios, "PENDIN", 0)
            self.assertEqual(after, before)
        finally:
            if child.poll() is None:
                child.kill()
                child.wait()
            os.close(master)
            os.close(slave)


if __name__ == "__main__":
    unittest.main()

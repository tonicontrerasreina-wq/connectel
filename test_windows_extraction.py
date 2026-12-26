"""RAR, 7z and split archives open with the library included in Windows."""
import asyncio
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from test_v430_fixes import app

RAR = Path(os.environ.get("ProgramFiles", r"C:\\Program Files")) / "WinRAR" / "Rar.exe"
SEVEN = Path(os.environ.get("ProgramFiles", r"C:\\Program Files")) / "7-Zip" / "7z.exe"


def run(*command, cwd):
    subprocess.run([str(x) for x in command], cwd=str(cwd), check=True, stdout=subprocess.DEVNULL,
                   creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))


@unittest.skipUnless(os.name == "nt", "Windows")
class WindowsExtractionTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.source = self.root / "src"
        (self.source / "Niño" / "datos").mkdir(parents=True)
        self.big = os.urandom(700_000)
        (self.source / "Niño" / "juego.exe").write_bytes(self.big)
        (self.source / "Niño" / "datos" / "vacio.txt").write_bytes(b"")
        self.game = self.root / "Demo"
        self.game.mkdir()
        # As on a PC without any of these programs.
        patcher = patch.object(app, "_find_extractor_commands", return_value=[])
        patcher.start()
        self.addCleanup(patcher.stop)

    def extract(self, paths):
        app._extract_downloaded_game(self.game, paths)
        self.assertEqual((self.game / "juego.exe").read_bytes(), self.big)
        self.assertEqual((self.game / "datos" / "vacio.txt").read_bytes(), b"")
        self.assertFalse(any(p.exists() for p in paths))

    def test_seven_zip_made_by_windows(self):
        tar = Path(os.environ["SystemRoot"]) / "System32" / "tar.exe"
        try:
            run(tar, "-a", "-cf", self.game / "Demo.7z", "Niño", cwd=self.source)
        except (OSError, subprocess.CalledProcessError):
            self.skipTest("tar.exe cannot write 7z here")
        # Split it in volumes, as the big games come.
        data = (self.game / "Demo.7z").read_bytes()
        (self.game / "Demo.7z").unlink()
        parts = []
        for i in range(0, len(data), 300_000):
            parts.append(self.game / f"Demo.7z.{i // 300_000 + 1:03}")
            parts[-1].write_bytes(data[i:i + 300_000])
        self.assertGreater(len(parts), 2)
        self.extract(parts)

    @unittest.skipUnless(RAR.is_file(), "WinRAR")
    def test_rar_volumes(self):
        run(RAR, "a", "-idq", "-r", "-v200k", self.game / "Demo.rar", "Niño", cwd=self.source)
        self.extract(sorted(self.game.glob("*.rar")))

    @unittest.skipUnless(RAR.is_file(), "WinRAR")
    def test_missing_volumes_keep_the_download(self):
        run(RAR, "a", "-idq", "-r", "-v200k", self.game / "Demo.rar", "Niño", cwd=self.source)
        parts = sorted(self.game.glob("*.rar"))
        for lost, message in ((parts[1], "parte 2"), (parts[-1], "incompleto")):
            data = lost.read_bytes()
            lost.unlink()
            rest = [p for p in parts if p != lost]
            with self.assertRaisesRegex(RuntimeError, message):
                app._extract_downloaded_game(self.game, rest)
            self.assertTrue(all(p.exists() for p in rest))
            self.assertFalse((self.game / "juego.exe").exists())
            lost.write_bytes(data)

    @unittest.skipUnless(RAR.is_file(), "WinRAR")
    def test_password_is_explained(self):
        run(RAR, "a", "-idq", "-r", "-pclave", self.game / "Demo.rar", "Niño", cwd=self.source)
        with self.assertRaisesRegex(RuntimeError, "contraseña"):
            app._extract_downloaded_game(self.game, [self.game / "Demo.rar"])

    @unittest.skipUnless(SEVEN.is_file(), "7-Zip")
    def test_split_zip_and_cancel(self):
        run(SEVEN, "a", "-bso0", "-bsp0", "-tzip", "-v200k", self.game / "Demo.zip", "Niño", cwd=self.source)
        parts = sorted(self.game.glob("Demo.zip.*"))
        with self.assertRaises(asyncio.CancelledError):
            app._extract_with_windows(parts[0], self.root / "otro", lambda: True)
        self.extract(parts)

    def test_volumes_are_found_in_order(self):
        for name in ("a.part01.rar", "a.part02.rar", "a.part10.rar", "b.rar", "b.r00", "b.r01", "c.rar"):
            (self.game / name).write_bytes(b"x")
        names = lambda first: [p.name for p in app._archive_volumes(self.game / first)]
        self.assertEqual(names("b.rar"), ["b.rar", "b.r00", "b.r01"])
        self.assertEqual(names("c.rar"), ["c.rar"])
        with self.assertRaisesRegex(RuntimeError, "parte 3"):
            names("a.part01.rar")


if __name__ == "__main__":
    unittest.main()

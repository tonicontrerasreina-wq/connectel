"""Completed Telegram archives become a usable folder; explicit setups run."""
import asyncio
import io
import os
import subprocess
import tempfile
import types
import unittest
import zipfile
from pathlib import Path
from unittest.mock import patch

from test_v430_fixes import Msg, app, backend_no_threads


class AutoExtractionTest(unittest.TestCase):
    def test_completed_download_is_extracted_before_job_is_done(self):
        buffer = io.BytesIO()
        with zipfile.ZipFile(buffer, "w") as zf:
            zf.writestr("Demo/game.exe", b"game")
        payload = buffer.getvalue()
        backend = backend_no_threads()
        backend.dialog = types.SimpleNamespace(name="Videojuegos")
        backend.jobs = {"job": {"status": "queued"}}
        message = Msg(51, "Demo.zip", "Juego: Demo")
        message.file.size = len(payload)
        backend.telegram_messages = {51: message}
        backend._ingest_telegram_items([backend._telegram_item_from_message(message)])

        async def transfer(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
            Path(path).write_bytes(payload)
            progress(len(payload), len(payload))

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with (patch.object(app, "APP_DIR", root / "state"),
                  patch.object(app, "default_download_folder", return_value=root),
                  patch.object(app, "download_telegram_media", side_effect=transfer)):
                asyncio.run(backend._download_job("job", [51]))
            self.assertEqual(backend.jobs["job"]["status"], "done", backend.jobs["job"].get("error"))
            self.assertEqual((root / "Demo" / "game.exe").read_bytes(), b"game")
            self.assertFalse((root / "Demo" / "Demo.zip").exists())

    def test_zip_replaces_archive_with_one_ready_game_folder(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            game = root / "Demo"
            game.mkdir()
            archive = game / "Demo.zip"
            with zipfile.ZipFile(archive, "w") as zf:
                zf.writestr("Demo/game.exe", b"first")
            with patch.object(app, "APP_DIR", root / "state"):
                folder = app._extract_downloaded_game(game, [archive])
                exe = folder / "game.exe"
                self.assertEqual(exe.read_bytes(), b"first")
                self.assertFalse(archive.exists())
                self.assertFalse((folder / "Extraído").exists())

    def test_real_winrar_archive_when_installed(self):
        rar = Path(os.environ.get("ProgramFiles", r"C:\Program Files")) / "WinRAR" / "Rar.exe"
        if not rar.is_file():
            self.skipTest("WinRAR no está instalado")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            game = root / "Demo"
            game.mkdir()
            source = root / "game.txt"
            source.write_text("contenido de prueba", encoding="utf-8")
            archive = game / "Demo.rar"
            subprocess.run([str(rar), "a", "-m0", str(archive), source.name], cwd=str(root),
                           check=True, stdout=subprocess.DEVNULL,
                           creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
            with patch.object(app, "APP_DIR", root / "state"):
                folder = app._extract_downloaded_game(game, [archive])
            self.assertEqual((folder / "game.txt").read_text(encoding="utf-8"),
                             "contenido de prueba")
            self.assertFalse(archive.exists())

    def test_rejects_missing_volume_and_unsafe_zip_member(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            game = root / "Demo"
            game.mkdir()
            archive = game / "Demo.zip"
            with zipfile.ZipFile(archive, "w") as zf:
                zf.writestr("../escape.txt", "bad")
            with patch.object(app, "APP_DIR", root / "state"):
                with self.assertRaises(RuntimeError):
                    app._extract_downloaded_game(game, [archive])
                with self.assertRaises(RuntimeError):
                    app._extract_downloaded_game(game, [archive, game / "missing.zip"])
            self.assertFalse((root / "escape.txt").exists())
            self.assertTrue(archive.exists())

    def test_only_explicit_game_setup_is_started(self):
        with tempfile.TemporaryDirectory() as tmp:
            game = Path(tmp) / "Demo"
            game.mkdir()
            (game / "Demo.exe").write_bytes(b"game")
            self.assertIsNone(app._launch_downloaded_installer(game))
            (game / "setup.exe").write_bytes(b"installer")
            (game / "redist").mkdir()
            (game / "redist" / "setup.exe").write_bytes(b"dependency")
            with patch.object(app.subprocess, "Popen") as launch:
                self.assertEqual(app._launch_downloaded_installer(game), game / "setup.exe")
                launch.assert_called_once_with([str(game / "setup.exe")], cwd=str(game))

    def test_completed_setup_archive_starts_installer_after_removing_archive(self):
        buffer = io.BytesIO()
        with zipfile.ZipFile(buffer, "w") as zf:
            zf.writestr("Demo/setup.exe", b"installer")
        payload = buffer.getvalue()
        backend = backend_no_threads()
        backend.dialog = types.SimpleNamespace(name="Videojuegos")
        backend.jobs = {"job": {"status": "queued"}}
        message = Msg(52, "Demo.zip", "Juego: Demo")
        message.file.size = len(payload)
        backend.telegram_messages = {52: message}
        backend._ingest_telegram_items([backend._telegram_item_from_message(message)])

        async def transfer(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
            Path(path).write_bytes(payload)
            progress(len(payload), len(payload))

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            with (patch.object(app, "APP_DIR", root / "state"),
                  patch.object(app, "default_download_folder", return_value=root),
                  patch.object(app, "download_telegram_media", side_effect=transfer),
                  patch.object(app.subprocess, "Popen") as launch):
                asyncio.run(backend._download_job("job", [52]))
            self.assertEqual(backend.jobs["job"]["status"], "done", backend.jobs["job"].get("error"))
            self.assertFalse((root / "Demo" / "Demo.zip").exists())
            self.assertEqual((root / "Demo" / "setup.exe").read_bytes(), b"installer")
            launch.assert_called_once_with([str(root / "Demo" / "setup.exe")], cwd=str(root / "Demo"))

    def test_elevation_required_uses_windows_consent(self):
        with tempfile.TemporaryDirectory() as tmp:
            game = Path(tmp) / "Demo"
            game.mkdir()
            setup = game / "setup.exe"
            setup.write_bytes(b"installer")
            error = OSError("Se requiere elevación")
            error.winerror = 740
            with (patch.object(app.subprocess, "Popen", side_effect=error),
                  patch.object(app, "_start_elevated_installer") as elevated,
                  patch.object(app, "_installed_game_signature", return_value=None)):
                self.assertEqual(app._launch_downloaded_installer(game), setup)
                elevated.assert_called_once_with(setup)

    def test_cleanup_only_after_confirmed_install(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            source = root / "downloads" / "Demo"
            source.mkdir(parents=True)
            (source / "setup.exe").write_bytes(b"installer")
            (source / ".connectel-download-source").write_text("Creada por Connectel para esta descarga.\n")
            installed_root = root / "installed"
            installed = installed_root / "Demo"
            installed.mkdir(parents=True)
            (installed / "Demo.exe").write_bytes(b"game")
            before = (installed_root, None, ())
            after = (installed_root, installed, (("Demo.exe", 4, 1),))
            process = types.SimpleNamespace(wait=lambda: 0)
            with (patch.object(app, "_installed_game_signature", return_value=after),
                  patch.object(app, "default_download_folder", return_value=source.parent),
                  patch.object(app.time, "sleep")):
                app._watch_installer_and_cleanup(process, source, before)
            self.assertFalse(source.exists())
            source.mkdir()
            (source / "setup.exe").write_bytes(b"installer")
            with (patch.object(app, "_installed_game_signature", return_value=after),
                  patch.object(app, "default_download_folder", return_value=source.parent),
                  patch.object(app.time, "sleep")):
                app._watch_installer_and_cleanup(process, source, after)
            self.assertTrue(source.exists())


if __name__ == "__main__":
    unittest.main()

"""Offline tests for EA inventory and Telegram range download/restart."""
import asyncio
import importlib.util
import json
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest.mock import patch

# Reuse the test stub already used for 4.27.
class FloodWaitError(Exception):
    pass

fake = types.ModuleType('telethon')
fake.TelegramClient = object
fake.errors = types.SimpleNamespace(FloodWaitError=FloodWaitError)
fake.events = types.SimpleNamespace()
sys.modules['telethon'] = fake
sys.path.insert(0, str(Path(__file__).parent))
spec = importlib.util.spec_from_file_location('app429', Path(__file__).parent / 'telegram_downloader.py')
app = importlib.util.module_from_spec(spec)
spec.loader.exec_module(app)

class Message:
    id = 31
    document = types.SimpleNamespace(id=99)

class Client:
    def __init__(self, data, interrupt=False):
        self.data = data
        self.interrupt = interrupt
        self.offsets = []
        self.serial_calls = 0

    async def iter_download(self, message, *, offset=0, stride=None, request_size=None,
                            chunk_size=None, file_size=None, limit=None):
        self.offsets.append(offset)
        if self.interrupt and offset >= 2 * 1024 * 1024:
            raise asyncio.CancelledError()
        while offset < len(self.data):
            yield self.data[offset:offset + chunk_size]
            await asyncio.sleep(0)
            offset += stride

    async def download_media(self, message, *, file, progress_callback):
        self.serial_calls += 1
        Path(file).write_bytes(self.data)
        progress_callback(len(self.data), len(self.data))

class EAAndDownloadTests(unittest.TestCase):
    def test_ea_content_id_comes_from_installer_metadata(self):
        with tempfile.TemporaryDirectory() as td:
            game = Path(td)
            meta = game / '__Installer'
            meta.mkdir()
            (meta / 'installerdata.xml').write_text(
                '<Installer><contentIDs><contentID>EA.CONTENT-42</contentID></contentIDs></Installer>',
                encoding='utf-8',
            )
            self.assertEqual(app._ea_installer_content_id(game), 'EA.CONTENT-42')
            self.assertEqual(app._ea_game_record('Example', str(game))['content_id'], 'EA.CONTENT-42')

    def test_ea_without_visible_library_or_cached_titles_keeps_staged_game(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            game = root / 'EA Example'
            game.mkdir()
            (game / 'game.exe_DiP_Staged').write_bytes(b'partial')
            with (patch.object(app, 'APP_DIR', root), patch.object(app, '_ea_install_roots', return_value=[root]),
                  patch.object(app, '_ea_registry_records', return_value=[]),
                  patch.object(app, '_ea_uninstall_records', return_value=[]),
                  patch.object(app, '_ea_origin_manifest_records', return_value=[]),
                  patch.object(app, '_ea_visible_library', return_value=None)):
                games, message = app.scan_ea_library()
            self.assertEqual(len(games), 1)
            self.assertTrue(games[0]['installing'])
            self.assertIn('Biblioteca', message)

    def test_ea_empty_transient_view_does_not_erase_previous_titles(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            game = root / 'EA Example'
            game.mkdir()
            (game / 'game.exe_DiP_Staged').write_bytes(b'partial')
            (root / 'ea_library_titles.json').write_text('[]', encoding='utf-8')
            (root / 'ea_library_titles.json.vault.bak').write_text('["Another Game"]', encoding='utf-8')
            with (patch.object(app, 'APP_DIR', root), patch.object(app, '_ea_install_roots', return_value=[root]),
                  patch.object(app, '_ea_registry_records', return_value=[]),
                  patch.object(app, '_ea_uninstall_records', return_value=[]),
                  patch.object(app, '_ea_origin_manifest_records', return_value=[])):
                games, _ = app.scan_ea_library(titles=[])
            self.assertEqual({g['name'] for g in games}, {'EA Example', 'Another Game'})
            self.assertTrue(next(g for g in games if g['name'] == 'EA Example')['installing'])

    def test_ea_partial_nonempty_view_keeps_uninstalled_library_game(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            (root / 'ea_library_titles.json').write_text(
                '["Installed Before", "Still Visible"]', encoding='utf-8')
            with (patch.object(app, 'APP_DIR', root),
                  patch.object(app, '_ea_install_roots', return_value=[]),
                  patch.object(app, '_ea_registry_records', return_value=[]),
                  patch.object(app, '_ea_uninstall_records', return_value=[]),
                  patch.object(app, '_ea_origin_manifest_records', return_value=[])):
                games, _ = app.scan_ea_library(titles=['Still Visible'])
            by_name = {game['name']: game for game in games}
            self.assertEqual(set(by_name), {'Installed Before', 'Still Visible'})
            self.assertFalse(by_name['Installed Before']['installed'])
            self.assertEqual(json.loads((root / 'ea_library_titles.json').read_text(encoding='utf-8')),
                             ['Installed Before', 'Still Visible'])

    def test_ea_provider_cache_restores_title_after_uninstall(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            (root / 'providers_cache.json').write_text(
                '{"ea":[{"name":"Previously Installed","installed":true}]}', encoding='utf-8')
            with (patch.object(app, 'APP_DIR', root),
                  patch.object(app, '_ea_install_roots', return_value=[]),
                  patch.object(app, '_ea_registry_records', return_value=[]),
                  patch.object(app, '_ea_uninstall_records', return_value=[]),
                  patch.object(app, '_ea_origin_manifest_records', return_value=[])):
                games, _ = app.scan_ea_library(titles=['Another Game'])
            self.assertEqual({game['name'] for game in games}, {'Previously Installed', 'Another Game'})
            self.assertFalse(next(game for game in games if game['name'] == 'Previously Installed')['installed'])
            self.assertIn('Previously Installed', json.loads((root / 'ea_library_titles.json').read_text(encoding='utf-8')))

    def test_staged_install_stays_visible_and_does_not_claim_playable(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            game = root / 'EA Example'
            game.mkdir()
            (game / 'game.exe_DiP_Staged').write_bytes(b'partial')
            rows = app._ea_filesystem_records([root])
            games = app._ea_resolve_records(rows)
            self.assertEqual(len(games), 1)
            self.assertTrue(games[0]['installing'])
            self.assertFalse(games[0]['installed'])
            self.assertNotIn('install_progress', games[0])
            merged = app._ea_merge_visible_games(games, ['EA Example'])
            self.assertEqual(len(merged), 1)
            (game / 'game.exe_DiP_Staged').unlink()
            (game / 'game.exe').write_bytes(b'MZ')
            games = app._ea_resolve_records(app._ea_filesystem_records([root]))
            self.assertTrue(games[0]['installed'])
            self.assertFalse(games[0]['installing'])

    def test_installed_registry_game_and_removed_game(self):
        with tempfile.TemporaryDirectory() as td:
            install = Path(td) / 'Games' / 'Sports Example'
            (install / '__Installer').mkdir(parents=True)
            (install / '__Installer' / 'installerdata.xml').write_text('<Installer><displayName>Sports Example</displayName></Installer>', encoding='utf8')
            records = [('Sports Example', str(install), 'game-id-111', 'EA registry')]
            games = app._ea_resolve_records(records)
            self.assertEqual(len(games), 1)
            self.assertEqual(games[0]['source'], 'ea')
            self.assertEqual(games[0]['name'], 'Sports Example')
            self.assertFalse(games[0]['installed'])
            self.assertTrue(games[0]['installing'])
            (install / '__Installer' / 'installerdata.xml').unlink()
            self.assertEqual(app._ea_resolve_records(records), [])
            (install / 'game.exe').write_bytes(b'MZ')
            self.assertEqual(len(app._ea_resolve_records(records)), 1)
            (install / 'game.exe').unlink()
            install.rmdir() if not (install / '__Installer').exists() else (install / '__Installer').rmdir()
            self.assertEqual(app._ea_resolve_records(records), [])

    def test_old_registry_and_empty_folder_do_not_prove_a_game(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / 'Old Entry'
            p.mkdir()
            self.assertEqual(app._ea_resolve_records([('Old Entry', str(p), 'id', 'EA registry')]), [])
            (p / 'setup.exe').write_bytes(b'MZ')
            self.assertEqual(app._ea_resolve_records([('Old Entry', str(p), 'id', 'EA registry')]), [])

    def test_multipart_resumes_verified_ranges_and_repairs_tamper(self):
        payload = bytes(i % 251 for i in range(4 * 1024 * 1024 + 317))
        async def run(c, path):
            await app.download_telegram_media(c, Message(), path, len(payload), lambda *args: None)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            with patch.dict(os.environ, {'TV_DOWNLOAD_WORKERS': '1'}), patch.object(app, 'APP_DIR', Path(td) / 'vault-data'):
                with self.assertRaises(asyncio.CancelledError):
                    asyncio.run(run(Client(payload, interrupt=True), path))
                state = app.download_identity_path(path, "resume")
                self.assertFalse(path.with_name(path.name + '.state.json').exists())
                self.assertTrue(state.is_file())
                saved = json.loads(state.read_text(encoding='utf8'))
                self.assertIn('0', saved['hashes'])
                # Tamper the recorded range; next run must detect it and redownload.
                with path.open('r+b') as f:
                    f.seek(0)
                    f.write(b'WRONG')
                c = Client(payload)
                asyncio.run(run(c, path))
                self.assertEqual(path.read_bytes(), payload)
                self.assertIn(0, c.offsets)
                self.assertFalse(state.exists())

    def test_complete_resume_skips_verified_prefix(self):
        payload = b'abc' * (2 * 1024 * 1024)
        async def run(c, path):
            await app.download_telegram_media(c, Message(), path, len(payload), lambda *args: None)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            with patch.dict(os.environ, {'TV_DOWNLOAD_WORKERS': '1'}), patch.object(app, 'APP_DIR', Path(td) / 'data'):
                with self.assertRaises(asyncio.CancelledError):
                    asyncio.run(run(Client(payload, interrupt=True), path))
                c = Client(payload)
                asyncio.run(run(c, path))
                self.assertEqual(path.read_bytes(), payload)
                self.assertNotIn(0, c.offsets)
                self.assertEqual(c.serial_calls, 0)

    def test_completed_ranges_survive_interruption_before_publication(self):
        payload = b'abc' * (2 * 1024 * 1024)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            with patch.dict(os.environ, {'TV_DOWNLOAD_WORKERS': '1'}), patch.object(app, 'APP_DIR', Path(td) / 'data'):
                client = Client(payload)
                asyncio.run(app.download_telegram_media(client, Message(), path, len(payload),
                                                        lambda *args: None, preserve_resume=True))
                state = app.download_identity_path(path, 'resume')
                self.assertTrue(state.is_file())
                resumed_client = Client(payload)
                asyncio.run(app.download_telegram_media(resumed_client, Message(), path, len(payload),
                                                        lambda *args: None, preserve_resume=True))
                self.assertEqual(resumed_client.offsets, [])
                self.assertEqual(path.read_bytes(), payload)
                self.assertTrue(state.is_file())
                final = Path(td) / 'archive'
                path.replace(final)
                self.assertTrue(app._telegram_recover_published_file(Message(), final, path, len(payload)))
                with final.open('r+b') as f:
                    f.write(b'WRONG')
                self.assertFalse(app._telegram_recover_published_file(Message(), final, path, len(payload)))

    def test_mode_is_selected_once_per_transfer(self):
        payload = b'abc' * (2 * 1024 * 1024)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            with patch.object(app, 'APP_DIR', Path(td) / 'data'), patch.object(app, 'download_mode', side_effect=['normal', 'custom']) as mode:
                asyncio.run(app.download_telegram_media(Client(payload), Message(), path, len(payload), lambda *args: None))
                self.assertEqual(mode.call_count, 1)
                self.assertEqual(path.read_bytes(), payload)

    def test_diagnosis_reports_only_measured_evidence(self):
        self.assertIn('escrituras', app._telegram_transfer_diagnosis(10, 3, 0.1))
        self.assertIn('hashes', app._telegram_transfer_diagnosis(10, 0.1, 3))
        self.assertIn('Sin evidencia suficiente', app._telegram_transfer_diagnosis(10, 0.1, 0.1))
        self.assertIn('insuficientes', app._telegram_transfer_diagnosis(0, 0, 0))
        with tempfile.TemporaryDirectory() as td, patch.object(app, 'APP_DIR', Path(td)):
            app.write_telegram_diagnostic({'backend': 'TDLib nativo'})
            diagnostic = (Path(td) / 'telegram_diagnostico.txt').read_text(encoding='utf-8')
            self.assertIn('diagnosis_confidence: insuficiente', diagnostic)

    def test_native_selection_respects_limits_and_preserves_partial_ranges(self):
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            with patch.object(app, 'APP_DIR', Path(td) / 'data'):
                for mode in ('normal', 'auto', 'turbo'):
                    self.assertTrue(app._prefer_tdlib(mode, 100 * 1024 * 1024, 1, path))
                self.assertFalse(app._prefer_tdlib('custom', 100 * 1024 * 1024, 1, path))
                self.assertFalse(app._prefer_tdlib('auto', 100, 1, path))
                self.assertFalse(app._prefer_tdlib('auto', 100 * 1024 * 1024, None, path))
                path.write_bytes(b'partial')
                checkpoint = app.download_identity_path(path, 'resume')
                checkpoint.write_text('{}', encoding='utf-8')
                self.assertFalse(app._prefer_tdlib('turbo', 100 * 1024 * 1024, 1, path))

    def test_transfer_reports_real_mode_and_pending_ranges(self):
        payload = b'abc' * (2 * 1024 * 1024)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            pending, modes, active, reads = [], [], [], []
            def telemetry(value):
                active.append(value)
            telemetry.pending = pending.append
            telemetry.mode = modes.append
            telemetry.reads = reads.append
            with patch.object(app, 'APP_DIR', Path(td) / 'data'), patch.object(app, 'download_mode', return_value='normal'):
                asyncio.run(app.download_telegram_media(Client(payload), Message(), path, len(payload), lambda *args: None, telemetry))
            self.assertEqual(modes, ['normal'])
            self.assertGreater(pending[0], 0)
            self.assertEqual(pending[-1], 0)
            self.assertEqual(active[-1], 0)
            self.assertTrue(reads)
            self.assertEqual(reads[-1], 0)

    def test_resume_hashing_does_not_block_telegram_event_loop(self):
        import time
        payload = b'abc' * (2 * 1024 * 1024)
        def slow_check(*args):
            time.sleep(.2)
            return {}
        async def run(path):
            transfer = asyncio.create_task(app.download_telegram_media(
                Client(payload), Message(), path, len(payload), lambda *args: None))
            await asyncio.sleep(.03)
            self.assertFalse(transfer.done())
            await transfer
        with tempfile.TemporaryDirectory() as td:
            with patch.object(app, 'APP_DIR', Path(td) / 'data'), patch.object(app, '_telegram_load_resume', slow_check):
                asyncio.run(run(Path(td) / 'archive.part'))

    def test_resume_hashing_can_be_cancelled(self):
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'archive.part'
            path.write_bytes(b'a' * (2 * 1024 * 1024))
            with self.assertRaises(asyncio.CancelledError):
                app._telegram_local_digest(path, 0, path.stat().st_size, lambda: True)

if __name__ == '__main__':
    unittest.main(verbosity=2)

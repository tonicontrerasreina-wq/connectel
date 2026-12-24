"""The one-click download path must stay inside TelegramVault and avoid duplicate transfers."""
import asyncio
import importlib.util
import sys
import threading
import types
import unittest
from pathlib import Path
from unittest.mock import patch

if 'telethon' not in sys.modules:
    fake = types.ModuleType('telethon')
    fake.TelegramClient = object
    fake.errors = types.SimpleNamespace(FloodWaitError=type('FloodWaitError', (Exception,), {}))
    fake.events = types.SimpleNamespace()
    sys.modules['telethon'] = fake

spec = importlib.util.spec_from_file_location('telegramvault432', Path(__file__).parent / 'telegram_downloader.py')
app = importlib.util.module_from_spec(spec)
spec.loader.exec_module(app)

class OneClickTests(unittest.TestCase):
    def make_backend(self):
        backend = app.TelegramBackend.__new__(app.TelegramBackend)
        backend.client = types.SimpleNamespace(is_connected=lambda: True)
        backend.entity = object()
        backend.dialog = types.SimpleNamespace(name='Videojuegos')
        backend.state_lock = threading.RLock()
        backend.jobs = {}
        backend.pending_downloads = []
        backend.topic_id = None
        backend._save_pending_downloads = lambda: None
        backend.download_cancel_events = {}
        backend.items = [
            {'id': 41, 'name': 'game.7z.001', 'game': 'My Game'},
            {'id': 42, 'name': 'game.7z.002', 'game': 'My Game'},
            {'id': 43, 'name': 'other.zip', 'game': 'Other Game'},
        ]
        backend.item_by_id = {item['id']: item for item in backend.items}
        return backend

    def test_recovery_requires_same_account_chat_and_documents(self):
        b = self.make_backend()
        b.me = types.SimpleNamespace(id=7)
        b.entity = types.SimpleNamespace(id=55)
        b.topic_id = 9
        b.telegram_messages = {41: types.SimpleNamespace(document=types.SimpleNamespace(id=123))}
        b.pending_downloads = [{"account_id": "7", "chat_id": "55", "topic": 9,
                                "ids": [41], "folder": "C:\\Games", "documents": ["123"]}]
        calls = []
        async def start(ids, recovered=None):
            calls.append(ids)
        b.start_download = start
        asyncio.run(b._resume_pending_downloads())
        self.assertEqual(calls, [[41]])
        b.me.id = 8
        asyncio.run(b._resume_pending_downloads())
        b.me.id = 7
        b.telegram_messages[41].document.id = 456
        asyncio.run(b._resume_pending_downloads())
        self.assertEqual(calls, [[41]])

    def test_one_click_queues_all_parts_and_does_not_open_desktop(self):
        b = self.make_backend()
        called = []
        async def fake_job(job, ids):
            called.append(ids)
        async def run():
            with patch.object(b, '_download_job', fake_job):
                job = await b.start_download_game('My Game')
                await asyncio.sleep(0)
            self.assertEqual(called, [[41, 42]])
            self.assertEqual(b.jobs[job]['ids'], [41, 42])
            self.assertEqual(b.jobs[job]['status'], 'queued')
        asyncio.run(run())

    def test_jobs_report_the_game_for_its_cover_without_internal_data(self):
        b = self.make_backend()
        async def fake_job(job, ids):
            pass
        async def run():
            with patch.object(b, '_download_job', fake_job):
                first = await b.start_download_game('My Game')
                second = await b.start_download([43])
                await asyncio.sleep(0)
            snapshot = b.jobs_snapshot()
            self.assertEqual(snapshot[first]['game'], 'My Game')
            self.assertEqual(snapshot[second]['game'], 'Other Game')
            self.assertNotIn('pending_record', snapshot[first])
            self.assertIn('pending_record', b.jobs[first])
        asyncio.run(run())

    def test_double_click_returns_same_job_and_no_two_writers(self):
        b = self.make_backend()
        called = []
        async def fake_job(job, ids):
            called.append(ids)
        async def run():
            with patch.object(b, '_download_job', fake_job):
                first = await b.start_download_game('My Game')
                second = await b.start_download_game('My Game')
                self.assertEqual(first, second)
                with self.assertRaisesRegex(RuntimeError, 'Ya se está descargando'):
                    await b.start_download([41])
                await asyncio.sleep(0)
            self.assertEqual(called, [[41, 42]])
        asyncio.run(run())

    def test_queue_write_failure_does_not_leave_a_zombie_job(self):
        b = self.make_backend()
        def fail_save():
            raise OSError('disk unavailable')
        b._save_pending_downloads = fail_save
        async def run():
            with self.assertRaisesRegex(OSError, 'disk unavailable'):
                await b.start_download([41])
        asyncio.run(run())
        self.assertEqual(b.jobs, {})
        self.assertEqual(b.pending_downloads, [])
        self.assertEqual(b.download_cancel_events, {})

    def test_unknown_game_and_disconnected_session(self):
        b = self.make_backend()
        async def run():
            with self.assertRaisesRegex(ValueError, 'No se han encontrado archivos'):
                await b.start_download_game('Absent')
            b.client = types.SimpleNamespace(is_connected=lambda: False)
            with self.assertRaisesRegex(RuntimeError, 'Telegram no está conectado'):
                await b.start_download_game('My Game')
        asyncio.run(run())

    def test_go_ui_has_download_buttons_and_wired_server_endpoint(self):
        ui = (Path(__file__).parent / 'native_ui_windows.go').read_text(encoding='utf-8')
        self.assertIn('quickDownloadHits = append', ui)
        self.assertIn('"/api/download-game"', ui)
        self.assertIn('"Descargar"', ui)
        self.assertIn('reflect.DeepEqual(ns.Jobs, jobs.Jobs)', ui)

if __name__ == '__main__':
    unittest.main()

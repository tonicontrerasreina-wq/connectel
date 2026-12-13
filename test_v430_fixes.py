"""Regression tests for TelegramVault v4.30 repairs."""
import asyncio
import importlib.util
import os
import tempfile
import threading
import types
import unittest
from pathlib import Path
from unittest.mock import patch, Mock
import sys

if 'telethon' not in sys.modules:
    fake = types.ModuleType('telethon')
    fake.TelegramClient = object
    fake.errors = types.SimpleNamespace(FloodWaitError=type('FloodWaitError', (Exception,), {}))
    fake.events = types.SimpleNamespace()
    sys.modules['telethon'] = fake

spec = importlib.util.spec_from_file_location('app430', Path(__file__).parent / 'telegram_downloader.py')
app = importlib.util.module_from_spec(spec)
spec.loader.exec_module(app)


class File:
    def __init__(self, filename, size=16):
        self.name = filename
        self.size = size
        self.mime_type = 'application/octet-stream'


class Msg:
    def __init__(self, mid, filename, text='', album=None):
        self.id = mid
        self.file = File(filename)
        self.document = types.SimpleNamespace(id=mid + 700)
        self.message = text
        self.date = None
        self.grouped_id = album
        self.photo = None
        self.video = None
        self.audio = None
        self.voice = None


def backend_no_threads():
    b = app.TelegramBackend.__new__(app.TelegramBackend)
    b.items = []
    b.item_by_id = {}
    b.game_summaries = {}
    b.library_generation = 0
    b.state_lock = threading.RLock()
    b.jobs = {}
    b.pending_downloads = []
    b.download_cancel_events = {'job': threading.Event()}
    b.client = object()
    return b


class Test430(unittest.TestCase):
    def test_real_telegram_filename_kept_for_extraction(self):
        self.assertEqual(app.target_filename(Msg(1234, 'Title.part01.rar')), 'Title.part01.rar')
        self.assertEqual(app.target_filename(Msg(1235, 'Title.part02.rar')), 'Title.part02.rar')
        self.assertTrue(app._is_first_archive_volume(Path('Title.part01.rar')))
        self.assertFalse(app._is_first_archive_volume(Path('Title.part02.rar')))

    def test_volume_formats_and_missing_gaps(self):
        cases = {
            'Archive.7z.001': (1, 'numbered-archive'),
            'Archive.7z.002': (2, 'numbered-archive'),
            'Archive.zip.003': (3, 'numbered-archive'),
            'Archive.part01.rar': (1, 'rar-parts'),
            'Archive.part02.rar': (2, 'rar-parts'),
            'Archive.rar': (0, 'legacy-rar'),
            'Archive.r00': (1, 'legacy-rar'),
            'Archive.r01': (2, 'legacy-rar'),
        }
        for name, (index, family) in cases.items():
            with self.subTest(name=name):
                info = app.telegram_volume_info(name)
                self.assertEqual((info[2], info[0]), (index, family))
        self.assertEqual(app.telegram_missing_volumes([
            {'name':'Archive.7z.001'}, {'name':'Archive.7z.003'}]), [2])
        self.assertEqual(app.telegram_missing_volumes([
            {'name':'Archive.rar'}, {'name':'Archive.r01'}]), [1])
        self.assertEqual(app.telegram_missing_volumes([
            {'name':'Archive.rar'}]), [])
        self.assertEqual(app.telegram_missing_volumes([
            {'name':'Archive.part01-of-03.rar'}, {'name':'Archive.part02-of-03.rar'}]), [3])

    def test_caption_propagates_to_multipart_across_pages(self):
        b = backend_no_threads()
        first = b._telegram_item_from_message(Msg(400, 'opaque.7z.001', 'Juego: Mi Juego 2026'))
        b._ingest_telegram_items([first])
        second = b._telegram_item_from_message(Msg(401, 'opaque.7z.002'))
        b._ingest_telegram_items([second])
        self.assertEqual(first['game'], 'Mi Juego 2026')
        self.assertEqual(second['game'], 'Mi Juego 2026')
        self.assertEqual(b.game_summaries['Mi Juego 2026']['file_count'], 2)
        self.assertEqual(b.game_summaries['Mi Juego 2026']['missing_parts'], [])

    def test_album_can_group_setup_and_bin_files(self):
        b = backend_no_threads()
        files = [Msg(100, 'setup.exe', 'Juego: Álbum nuevo', 123456),
                 Msg(101, 'data1.bin', album=123456),
                 Msg(102, 'data2.bin', album=123456)]
        for f in files:
            b._ingest_telegram_items([b._telegram_item_from_message(f)])
        self.assertEqual(b.game_summaries['Álbum nuevo']['file_count'], 3)

    def test_album_with_two_different_titles_not_guessed(self):
        b=backend_no_threads()
        first=b._telegram_item_from_message(Msg(50,'part.7z.001','Juego: Uno'))
        second=b._telegram_item_from_message(Msg(51,'part.7z.002','Juego: Dos'))
        b._ingest_telegram_items([first,second])
        self.assertNotEqual(first['game'],second['game'])

    def test_no_distant_caption_misgrouping(self):
        b=backend_no_threads()
        a=b._telegram_item_from_message(Msg(10,'generic.7z.001','Juego: Antiguo'))
        b._ingest_telegram_items([a])
        z=b._telegram_item_from_message(Msg(2000,'generic.7z.002'))
        b._ingest_telegram_items([z])
        self.assertNotEqual(z['game'],'Antiguo')

    def test_ea_default_folder_scan_no_installed_false_positives(self):
        with tempfile.TemporaryDirectory() as td:
            root=Path(td)/'EA Games'
            valid=root/'Actual Game'
            (valid/'__Installer').mkdir(parents=True)
            (valid/'__Installer'/'installerdata.xml').write_text(
                '<root><displayName>Actual Game Deluxe</displayName></root>',encoding='utf-8')
            (valid/'Actual Game.exe').touch()
            (root/'Leftover Empty').mkdir()
            (root/'EA Desktop').mkdir()
            with patch.dict(os.environ, {'ProgramFiles': td, 'PROGRAMFILES': td}):
                roots=app._ea_install_roots()
                self.assertIn(root, roots)
                # Other actual EA installations on this machine are unrelated.
                entries=app._ea_filesystem_records([root])
                games=app._ea_resolve_records(entries)
                self.assertEqual([g['name'] for g in games], ['Actual Game Deluxe'])
                self.assertTrue(games[0]['installed'])

    def test_duplicate_file_names_disambiguated_only_if_colliding(self):
        b=backend_no_threads()
        for mid in (1,2):
            item=b._telegram_item_from_message(Msg(mid,'setup.exe','Juego: El mismo'))
            b._ingest_telegram_items([item])
        self.assertEqual(b._download_filename(b.item_by_id[1],Msg(1,'setup.exe')),'setup__telegram_1.exe')
        self.assertEqual(b._download_filename(b.item_by_id[2],Msg(2,'setup.exe')),'setup__telegram_2.exe')

    def test_diagnostic_files_contain_no_sensitive_values(self):
        with tempfile.TemporaryDirectory() as td:
            with patch.object(app, 'APP_DIR', Path(td)):
                app.write_ea_diagnostic({'confirmed_games': 4, 'reason':'instalaciones_confirmadas'})
                app.write_telegram_diagnostic({'backend':'Telethon', 'size_mib':12})
                all_text='\n'.join(x.read_text(encoding='utf-8') for x in Path(td).glob('*.txt'))
                self.assertNotIn('secret123', all_text)
                self.assertNotIn('C:\\Users', all_text)


if __name__=='__main__':
    unittest.main(verbosity=2)

class Test430EndToEnd(unittest.TestCase):
    def test_paused_queue_survives_disk_reload(self):
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / 'pending-downloads.json'
            message = Msg(51, 'single.zip', 'Juego: Demo')
            record = {'account_id': '1', 'chat_id': '2', 'topic': 3, 'ids': [51],
                      'documents': [str(message.document.id)], 'folder': td}
            first = backend_no_threads()
            first.pending_downloads_path = path
            first.pending_downloads = [record]
            first.jobs = {'job': {'status': 'downloading', 'ids': [51], 'pending_record': record}}
            first.pause_download('job')
            restarted = backend_no_threads()
            restarted.pending_downloads_path = path
            restarted.pending_downloads = restarted._load_pending_downloads()
            restarted.me = types.SimpleNamespace(id=1)
            restarted.entity = types.SimpleNamespace(id=2)
            restarted.topic_id = 3
            restarted.client = types.SimpleNamespace(is_connected=lambda: True)
            restarted.telegram_messages = {51: message}
            restarted.item_by_id = {51: {'id': 51}}
            asyncio.run(restarted._resume_pending_downloads())
            self.assertEqual(len(restarted.jobs), 1)
            self.assertEqual(next(iter(restarted.jobs.values()))['status'], 'paused')
            self.assertTrue(restarted.pending_downloads[0]['paused'])

    def test_job_persists_document_identity_resolved_after_queueing(self):
        b = backend_no_threads()
        b.dialog = types.SimpleNamespace(name='Videojuegos')
        b._save_pending_downloads = Mock()
        message = Msg(51, 'single.zip', 'Juego: Demo')
        b.telegram_messages = {51: message}
        b._ingest_telegram_items([b._telegram_item_from_message(message)])
        record = {'ids': [51], 'documents': ['']}
        b.pending_downloads = [record]
        b.jobs = {'job': {'status': 'queued', 'ids': [51], 'pending_record': record}}
        async def transfer(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
            Path(path).write_bytes(b'x' * expected)
        with tempfile.TemporaryDirectory() as td:
            with (patch.object(app, 'APP_DIR', Path(td) / 'data'),
                  patch.object(app, 'default_download_folder', return_value=Path(td)),
                  patch.object(app, 'download_telegram_media', side_effect=transfer),
                  patch.object(app, '_extract_downloaded_game', return_value=None)):
                asyncio.run(b._download_job('job', [51]))
        self.assertEqual(b.jobs['job']['status'], 'done')
        self.assertEqual(record['documents'], [str(message.document.id)])
        self.assertGreaterEqual(b._save_pending_downloads.call_count, 1)

    def test_job_refuses_changed_document_before_downloading(self):
        b = backend_no_threads()
        b.dialog = types.SimpleNamespace(name='Videojuegos')
        message = Msg(51, 'single.zip', 'Juego: Demo')
        b.telegram_messages = {51: message}
        b._ingest_telegram_items([b._telegram_item_from_message(message)])
        record = {'ids': [51], 'documents': ['different']}
        b.jobs = {'job': {'status': 'queued', 'ids': [51], 'pending_record': record}}
        with tempfile.TemporaryDirectory() as td:
            with (patch.object(app, 'default_download_folder', return_value=Path(td)),
                  patch.object(app, 'download_telegram_media', side_effect=AssertionError('unexpected transfer')) as transfer):
                asyncio.run(b._download_job('job', [51]))
        self.assertEqual(b.jobs['job']['status'], 'error')
        self.assertIn('cambió', b.jobs['job']['error'])
        transfer.assert_not_called()

    def test_paused_job_rejects_other_account_and_can_be_cancelled(self):
        b = backend_no_threads()
        b.me = types.SimpleNamespace(id=9)
        b.entity = types.SimpleNamespace(id=2)
        b.topic_id = 3
        b.client = types.SimpleNamespace(is_connected=lambda: True)
        b._save_pending_downloads = Mock()
        record = {'account_id': '1', 'chat_id': '2', 'topic': 3, 'ids': [51],
                  'documents': ['751'], 'paused': True}
        b.pending_downloads = [record]
        b.jobs = {'job': {'status': 'paused', 'ids': [51], 'pending_record': record}}
        with self.assertRaisesRegex(RuntimeError, 'cuenta'):
            asyncio.run(b.resume_download('job'))
        self.assertEqual(b.jobs['job']['status'], 'paused')
        self.assertIn(record, b.pending_downloads)
        b.cancel_download('job')
        self.assertEqual(b.jobs['job']['status'], 'cancelled')
        self.assertEqual(b.pending_downloads, [])

    def test_paused_queue_is_restored_without_starting_transfer(self):
        b = backend_no_threads()
        b.me = types.SimpleNamespace(id=1)
        b.entity = types.SimpleNamespace(id=2)
        b.topic_id = 3
        b.client = types.SimpleNamespace(is_connected=lambda: True)
        message = Msg(51, 'single.zip', 'Juego: Demo')
        b.telegram_messages = {51: message}
        b.item_by_id = {51: {'id': 51}}
        record = {'account_id': '1', 'chat_id': '2', 'topic': 3, 'ids': [51],
                  'documents': [str(message.document.id)], 'paused': True, 'folder': 'test'}
        b.pending_downloads = [record]
        async def run():
            await b._resume_pending_downloads()
            await b._resume_pending_downloads()
        with patch.object(b, '_download_job', side_effect=AssertionError('started while paused')):
            asyncio.run(run())
        self.assertEqual(len(b.jobs), 1)
        self.assertEqual(next(iter(b.jobs.values()))['status'], 'paused')

    def test_pause_resume_keeps_persistent_job_and_finishes(self):
        b = backend_no_threads()
        b.dialog = types.SimpleNamespace(name='Videojuegos')
        b.me = types.SimpleNamespace(id=1)
        b.entity = types.SimpleNamespace(id=2)
        b.topic_id = 3
        b.client = types.SimpleNamespace(is_connected=lambda: True)
        b.config = {}
        b._save_pending_downloads = Mock()
        message = Msg(51, 'single.zip', 'Juego: Demo')
        b.telegram_messages = {51: message}
        b._ingest_telegram_items([b._telegram_item_from_message(message)])
        record = {'account_id': '1', 'chat_id': '2', 'topic': 3, 'ids': [51],
                  'documents': [str(message.document.id)]}
        b.pending_downloads = [record]
        started = asyncio.Event()
        async def transfer(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
            started.set()
            while True:
                progress(0, expected)
                await asyncio.sleep(.01)
        async def complete(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
            Path(path).write_bytes(b'x' * expected)
            progress(expected, expected)
        async def run(root):
            b.jobs = {'job': {'status': 'queued', 'folder': str(root), 'ids': [51], 'pending_record': record}}
            with patch.object(app, 'download_telegram_media', side_effect=transfer):
                task = asyncio.create_task(b._download_job('job', [51]))
                await asyncio.wait_for(started.wait(), 2)
                b.pause_download('job')
                await asyncio.wait_for(task, 2)
            self.assertEqual(b.jobs['job']['status'], 'paused')
            self.assertTrue(record['paused'])
            self.assertIn(record, b.pending_downloads)
            with (patch.object(app, 'download_telegram_media', side_effect=complete),
                  patch.object(app, '_extract_downloaded_game', return_value=None)):
                await b.resume_download('job')
                for _ in range(200):
                    if b.jobs['job']['status'] == 'done':
                        break
                    await asyncio.sleep(.01)
            self.assertEqual(b.jobs['job']['status'], 'done')
            self.assertNotIn(record, b.pending_downloads)
            self.assertTrue((root / 'Demo' / 'single.zip').is_file())
        with tempfile.TemporaryDirectory() as td, patch.object(app, 'APP_DIR', Path(td) / 'data'):
            asyncio.run(run(Path(td)))

    def test_stalled_job_does_not_report_stale_speed(self):
        b = backend_no_threads()
        b.jobs = {"j": {"status": "downloading", "speed_mbps": 12,
                         "remaining_seconds": 9, "_last_progress_at": app.time.monotonic() - 5}}
        snapshot = b.jobs_snapshot()["j"]
        self.assertEqual(snapshot["speed_mbps"], 0)
        self.assertTrue(snapshot["stalled"])
        self.assertIsNone(snapshot["remaining_seconds"])
        self.assertNotIn("_last_progress_at", snapshot)
        self.assertEqual(b.jobs["j"]["speed_mbps"], 12)

    def test_download_preference_and_queued_destination(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            original = root / 'descargas anteriores'
            selected = root / 'descargas nuevas'
            with patch.object(app, 'APP_DIR', root):
                (root / 'vault-preferences.json').write_text(app.json.dumps({
                    'download_path': str(selected), 'portable_path': str(root / 'portables'),
                    'installed_path': str(root / 'instalados')}), encoding='utf-8')
                self.assertEqual(app.default_download_folder('chat'), selected)
                b = backend_no_threads()
                b.dialog = types.SimpleNamespace(name='Videojuegos')
                b.jobs = {'job': {'status': 'queued', 'folder': str(original)}}
                m = Msg(51, 'single.zip', 'Juego: Demo')
                b.telegram_messages = {51: m}
                b._ingest_telegram_items([b._telegram_item_from_message(m)])
                async def transfer(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
                    Path(path).write_bytes(b'x' * expected)
                with (patch.object(app, 'download_telegram_media', side_effect=transfer),
                      patch.object(app, '_extract_downloaded_game', return_value=None)):
                    asyncio.run(b._download_job('job', [51]))
                self.assertEqual(b.jobs['job']['status'], 'done')
                self.assertTrue((original / 'Demo' / 'single.zip').is_file())
                self.assertFalse(selected.exists())

    def test_auto_job_prefers_native_transfer_when_available(self):
        b = backend_no_threads()
        b.dialog = types.SimpleNamespace(name='Videojuegos')
        b.me = types.SimpleNamespace(id=1)
        b.config = {'api_id': 1, 'api_hash': 'test'}
        b.jobs = {'job': {'status': 'queued'}}
        message = Msg(51, 'single.zip', 'Juego: Demo')
        b.telegram_messages = {51: message}
        b._ingest_telegram_items([b._telegram_item_from_message(message)])
        def native(api_id, api_hash, account, msg, path, expected, progress, publish):
            Path(path).write_bytes(b'x' * expected)
            progress(expected, expected)
            publish()
            return True
        with tempfile.TemporaryDirectory() as td:
            with (patch.object(app, 'APP_DIR', Path(td) / 'data'),
                  patch.object(app, 'default_download_folder', return_value=Path(td)),
                  patch.object(app, 'TELEGRAM_PIPELINE_MIN_BYTES', 1),
                  patch.object(app, 'download_mode', return_value='auto'),
                  patch.object(app, '_download_with_tdlib', side_effect=native) as engine,
                  patch.object(app, 'download_telegram_media', side_effect=AssertionError('unexpected fallback')),
                  patch.object(app, '_extract_downloaded_game', return_value=None)):
                asyncio.run(b._download_job('job', [51]))
            self.assertEqual(b.jobs['job']['status'], 'done')
            engine.assert_called_once()
            self.assertTrue((Path(td) / 'Demo' / 'single.zip').is_file())

    def test_truncated_download_preserves_existing_file(self):
        b = backend_no_threads()
        b.dialog = types.SimpleNamespace(name='Videojuegos')
        b.jobs = {'job': {'status': 'queued'}}
        message = Msg(51, 'single.zip', 'Juego: Demo')
        b.telegram_messages = {51: message}
        b._ingest_telegram_items([b._telegram_item_from_message(message)])
        async def truncated(client, msg, path, expected, progress, telemetry=None, preserve_resume=False):
            Path(path).write_bytes(b'bad')
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / 'Demo'
            root.mkdir()
            previous = root / 'single.zip'
            previous.write_bytes(b'previous contents')
            with (patch.object(app, 'default_download_folder', return_value=Path(td)),
                  patch.object(app, 'download_telegram_media', side_effect=truncated)):
                asyncio.run(b._download_job('job', [51]))
            self.assertEqual(b.jobs['job']['status'], 'error')
            self.assertEqual(previous.read_bytes(), b'previous contents')

    def test_incomplete_volume_set_does_not_extract_or_launch(self):
        b=backend_no_threads()
        b.dialog=types.SimpleNamespace(name='Videojuegos')
        b.telegram_messages={}
        b.jobs={'job':{'status':'queued'}}
        for mid, filename in ((1,'Demo.7z.001'),(3,'Demo.7z.003')):
            m=Msg(mid,filename,'Juego: Demo')
            b.telegram_messages[mid]=m
            b._ingest_telegram_items([b._telegram_item_from_message(m)])
        self.assertEqual(b.game_summaries['Demo']['missing_parts'],[2])
        async def fake_download(client,msg,path,expected,progress,telemetry=None,preserve_resume=False):
            Path(path).write_bytes(b'X'*expected)
            progress(expected,expected)
        with tempfile.TemporaryDirectory() as td:
            with patch.object(app,'default_download_folder',return_value=Path(td)):
                with patch.object(app,'download_telegram_media',side_effect=fake_download):
                    with patch.object(app,'_postprocess_telegram_game',side_effect=AssertionError('unsafe execution')):
                        asyncio.run(b._download_job('job',[1,3]))
            self.assertEqual(b.jobs['job']['status'],'done')
            self.assertIn('partes ausentes',b.jobs['job']['name'])
            self.assertTrue((Path(td)/'Demo'/'Demo.7z.001').is_file())
            self.assertTrue((Path(td)/'Demo'/'Demo.7z.003').is_file())

    def test_same_size_different_document_not_falsely_cached(self):
        b=backend_no_threads()
        b.dialog=types.SimpleNamespace(name='Videojuegos')
        b.telegram_messages={}
        b.jobs={'job':{'status':'queued'}}
        m=Msg(51,'single.zip','Juego: Demo')
        b.telegram_messages[51]=m
        b._ingest_telegram_items([b._telegram_item_from_message(m)])
        async def fake_download(client,msg,path,expected,progress,telemetry=None,preserve_resume=False):
            Path(path).write_bytes(b'X'*expected)
            progress(expected,expected)
        with tempfile.TemporaryDirectory() as td:
            root=Path(td)/'Demo'
            root.mkdir()
            (root/'single.zip').write_bytes(b'Y'*m.file.size)
            with patch.object(app,'default_download_folder',return_value=Path(td)):
                with patch.object(app,'download_telegram_media',side_effect=fake_download) as download_mock:
                    # The payload is deliberately invalid ZIP; isolate this
                    # document-identity test from archive extraction.
                    with patch.object(app,'_extract_downloaded_game',return_value=None):
                        asyncio.run(b._download_job('job',[51]))
                    self.assertEqual(download_mock.call_count,1)
            self.assertEqual((root/'single.zip').read_bytes(),b'X'*m.file.size)

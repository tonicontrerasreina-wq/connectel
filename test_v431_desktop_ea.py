"""Offline checks of the Telegram Desktop / EA native integration (no account needed)."""
import asyncio
import importlib.util
import json
import os
import sys
import tempfile
import threading
import types
import unittest
from pathlib import Path
from unittest.mock import patch

fake = types.ModuleType('telethon')
fake.TelegramClient = object
fake.errors = types.SimpleNamespace(FloodWaitError=type('FloodWaitError', (Exception,), {}))
fake.events = types.SimpleNamespace()
sys.modules['telethon'] = fake
spec = importlib.util.spec_from_file_location('telegramvault431', Path(__file__).parent / 'telegram_downloader.py')
app = importlib.util.module_from_spec(spec)
spec.loader.exec_module(app)

Channel = type('Channel', (), {})
Chat = type('Chat', (), {})

class TelegramDesktopAndEATests(unittest.TestCase):
    def test_public_private_and_unsupported_messages(self):
        ch=Channel(); ch.username='GameArchive'; ch.id=12345
        self.assertEqual(app.telegram_desktop_link(ch, 77), 'https://t.me/GameArchive/77')
        ch.username=''
        self.assertEqual(app.telegram_desktop_link(ch, 77), 'tg://privatepost?channel=12345&post=77')
        self.assertIsNone(app.telegram_desktop_link(ch, 0))
        group=Chat(); group.id=556
        self.assertIsNone(app.telegram_desktop_link(group, 77))
        self.assertIsNone(app.telegram_desktop_link(None, 77))

    def test_import_finds_only_complete_and_named_files(self):
        with tempfile.TemporaryDirectory() as td:
            root=Path(td)
            (root/'Archive.7z.001').write_bytes(b'abc')
            self.assertEqual(app.telegram_desktop_find_download('Archive.7z.001', 3, [root]), root/'Archive.7z.001')
            self.assertIsNone(app.telegram_desktop_find_download('Archive.7z.001', 99, [root]))
            self.assertIsNone(app.telegram_desktop_find_download('../Archive.7z.001', 3, [root]))
            self.assertIsNone(app.telegram_desktop_find_download('Archive.7z.001', 0, [root]))
            self.assertIsNone(app.telegram_desktop_find_download('not-here.rar', 4, [root]))

    def _fake_backend(self):
        b=app.TelegramBackend.__new__(app.TelegramBackend)
        b.item_by_id = {101: {'name':'Archive.7z.001','download_name':'Archive.7z.001','size':3,'game':'Test Game'},
                        102: {'name':'Archive.7z.002','download_name':'Archive.7z.002','size':4,'game':'Test Game'}}
        b.items=list(b.item_by_id.values())
        b.state_lock=threading.RLock()
        b.dialog=types.SimpleNamespace(name='Videojuegos')
        b.entity=Channel(); b.entity.username='GameArchive'; b.entity.id=12345
        return b

    def test_open_selected_uses_real_links_not_telethon_download(self):
        b=self._fake_backend()
        with tempfile.TemporaryDirectory() as td, patch.object(app, 'APP_DIR', Path(td)):
            with patch.object(app.os, 'name', 'nt'):
                with patch.object(app.os, 'startfile', create=True) as start:
                    result=asyncio.run(b.open_selected_in_telegram_desktop([101,102]))
            self.assertEqual(result['links'],2)
            start.assert_called_once_with('https://t.me/GameArchive/101')
            saved=(Path(td)/'telegram_desktop_enlaces.txt').read_text(encoding='utf8')
            self.assertIn('https://t.me/GameArchive/102',saved)

    def test_import_two_parts_and_do_not_execute(self):
        b=self._fake_backend()
        with tempfile.TemporaryDirectory() as td:
            base=Path(td)
            downloads=base/'desktop';downloads.mkdir()
            dest=base/'vault'
            (downloads/'Archive.7z.001').write_bytes(b'abc')
            (downloads/'Archive.7z.002').write_bytes(b'abcd')
            with patch.object(app,'telegram_desktop_download_roots',return_value=[downloads]), \
                 patch.object(app,'default_download_folder',return_value=dest), patch.object(app,'APP_DIR',base/'vault-data'):
                result=b.import_telegram_desktop_downloads([101,102])
                self.assertEqual(result['imported'],2)
                self.assertEqual(result['missing'],[])
                self.assertEqual((dest/'Test Game'/'Archive.7z.001').read_bytes(),b'abc')
                self.assertEqual(list((dest/'Test Game').glob('*.json')), [])
                marker=json.loads(app.download_identity_path(dest/'Test Game'/'Archive.7z.001').read_text())
                self.assertTrue(marker['imported_from_telegram_desktop'])
                self.assertNotIn('document_id',marker)
                second=b.import_telegram_desktop_downloads([101,102])
                self.assertEqual(second['existing'],2)

    def test_ea_launcher_open_and_installed_play(self):
        b=self._fake_backend()
        launcher = Path('C:/EA/EALauncher.exe')
        with patch.object(app, '_ea_launcher_path', return_value=launcher):
            with patch.object(app.os, 'startfile', create=True) as start:
                self.assertTrue(b.provider_action('ea', '', '', 'library')['ok'])
                start.assert_called_once_with(str(launcher))
        with tempfile.TemporaryDirectory() as folder:
            binary = Path(folder) / 'Game.exe'
            b.provider_games = {'ea': [{'source_id': 'ea-123', 'installed': True, 'install_path': folder}]}
            with (patch.object(app, '_ea_find_game_executable', return_value=binary),
                  patch.object(app.os, 'startfile', create=True) as start,
                  patch.object(app.os, 'name', 'nt')):
                result = b.provider_action('ea', 'ea-123', '', 'play')
                self.assertTrue(result['ok'])
                self.assertEqual(result['launch_ea_exe'], str(binary))
            start.assert_not_called()
        with self.assertRaises(ValueError):
            b.provider_action('ea', 'not-installed', '', 'play')


if __name__ == '__main__':
    unittest.main()

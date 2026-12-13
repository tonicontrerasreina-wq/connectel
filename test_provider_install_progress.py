import json
import tempfile
import threading
import unittest
from pathlib import Path
from unittest.mock import patch
from test_ea_and_download_v429 import app


class ProviderInstallProgressTest(unittest.TestCase):
    def test_remote_playtime_survives_failed_refresh_only_for_same_account(self):
        backend = object.__new__(app.TelegramBackend)
        backend.state_lock = threading.RLock()
        backend.provider_games = {'steam': [
            {'name': 'Example', 'source_id': '123', 'account_id': 'user-a', 'playtime_minutes': 90}]}
        backend.provider_watches = set()
        backend.provider_messages = {}
        backend.provider_last_sync = {}
        backend.library_generation = 0
        with patch.object(app, 'find_steam_dir', return_value=None):
            backend._apply_provider_result('steam', [
                {'name': 'Example renamed', 'source_id': '123', 'account_id': 'user-a', 'playtime_minutes': None}], '')
            self.assertEqual(backend.provider_games['steam'][0]['playtime_minutes'], 90)
            backend._apply_provider_result('steam', [
                {'name': 'Example', 'source_id': '123', 'account_id': 'user-a', 'playtime_minutes': 0}], '')
            self.assertEqual(backend.provider_games['steam'][0]['playtime_minutes'], 0)
            backend._apply_provider_result('steam', [
                {'name': 'Example', 'source_id': '123', 'account_id': 'user-b', 'playtime_minutes': None}], '')
            self.assertIsNone(backend.provider_games['steam'][0]['playtime_minutes'])

    def test_in_progress_game_survives_temporary_empty_provider_result(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            folder = root / 'steamapps'
            folder.mkdir()
            (folder / 'appmanifest_123.acf').write_text('"AppState" { "appid" "123" "name" "Example" "StateFlags" "1026" "BytesToDownload" "1000" "BytesDownloaded" "250" }')
            backend = object.__new__(app.TelegramBackend)
            backend.state_lock = threading.RLock()
            backend.provider_games = {'steam':[{'name':'Example','source_id':'123','installed':False}]}
            backend.provider_watches = set()
            backend.provider_messages = {}
            backend.provider_last_sync = {}
            backend.library_generation = 0
            with patch.object(app, 'find_steam_dir', return_value=root):
                backend._apply_provider_result('steam', [], '')
            row = backend.provider_games['steam'][0]
            self.assertTrue(row['installing'])
            self.assertEqual(row['install_progress'],25.0)

    def test_steam_incomplete_and_completed(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            folder = root / 'steamapps'
            folder.mkdir()
            manifest = folder / 'appmanifest_123.acf'
            manifest.write_text('"AppState" { "appid" "123" "name" "Example" "installdir" "Game" "StateFlags" "1026" "BytesToDownload" "1000" "BytesDownloaded" "250" }')
            with patch.object(app, 'find_steam_dir', return_value=root):
                row = app.steam_installed_games(root)[123]
                self.assertTrue(row['installing'])
                self.assertEqual(row['install_progress'], 25.0)
                self.assertFalse(app.provider_installed_state('steam', '123'))
                manifest.write_text('"AppState" { "appid" "123" "name" "Example" "StateFlags" "4" }')
                self.assertTrue(app.provider_installed_state('steam', '123'))
                self.assertFalse(app.steam_installed_games(root)[123]['installing'])

    def test_epic_incomplete_manifest_is_not_playable(self):
        with tempfile.TemporaryDirectory() as tmp, patch.dict(app.os.environ, {'PROGRAMDATA': tmp}):
            root = Path(tmp)
            manifests = root / 'Epic' / 'EpicGamesLauncher' / 'Data' / 'Manifests'
            manifests.mkdir(parents=True)
            game = root / 'game'
            game.mkdir()
            file = manifests / 'game.item'
            data = {'AppName':'example', 'MainGameAppName':'example', 'CatalogNamespace':'ns', 'CatalogItemId':'id', 'InstallLocation':str(game), 'bIsIncompleteInstall':True}
            file.write_text(json.dumps(data))
            self.assertNotIn(('ns','id'), app.epic_installed_games())
            self.assertTrue(app.epic_installed_games(include_incomplete=True)[('ns','id')]['installing'])
            self.assertFalse(app.provider_installed_state('epic','ns:id'))
            data['bIsIncompleteInstall'] = False
            file.write_text(json.dumps(data))
            self.assertTrue(app.provider_installed_state('epic','ns:id'))

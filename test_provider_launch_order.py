import tempfile
import threading
import unittest
from pathlib import Path
from unittest.mock import patch

# This existing test module provides the optional Telegram dependency stub.
from test_ea_and_download_v429 import app


class LaunchOrderTest(unittest.TestCase):
    def test_ea_process_detection_handles_non_utf8_and_empty_output(self):
        from types import SimpleNamespace
        with patch.object(app.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout=b'"EADesktop.exe","123",\xe0')):
            self.assertTrue(app._ea_app_running())
        with patch.object(app.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout=None)):
            self.assertFalse(app._ea_app_running())

    def test_ea_play_when_process_query_returns_empty_output(self):
        from types import SimpleNamespace
        with tempfile.TemporaryDirectory() as root:
            game = Path(root) / 'game.exe'
            launcher = Path(root) / 'EALauncher.exe'
            game.touch(); launcher.touch()
            backend = object.__new__(app.TelegramBackend)
            backend.state_lock = threading.RLock()
            backend.provider_games = {'ea':[{'source_id':'example','name':'Example','installed':True,'install_path':root}]}
            with (patch.object(app, '_ea_find_game_executable', return_value=game),
                  patch.object(app, '_ea_launcher_path', return_value=launcher),
                  patch.object(app.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout=None))):
                result = backend.provider_action('ea','example','example','play')
            self.assertEqual(result['launch_ea_exe'],str(game))
            self.assertEqual(result['launch_ea_launcher'],str(launcher))

    def test_ea_does_not_force_launcher_window(self):
        with tempfile.TemporaryDirectory() as root:
            game = Path(root) / "game.exe"
            launcher = Path(root) / "launcher.exe"
            game.touch()
            launcher.touch()
            backend = object.__new__(app.TelegramBackend)
            backend.state_lock = threading.RLock()
            backend.provider_games = {"ea": [{"source_id": "example", "name": "Example", "installed": True, "install_path": root}]}
            calls = []
            with patch.object(app, "_ea_find_game_executable", return_value=game), patch.object(app, "_ea_launcher_path", return_value=launcher), patch.object(app, "_ea_app_running", return_value=False), patch.object(app.os, "startfile", side_effect=lambda path, **kw: calls.append(path)):
                result = backend.provider_action("ea", "example", "example", "play")
            self.assertEqual(result["launch_ea_exe"], str(game))
            self.assertEqual(result["launch_ea_launcher"], str(launcher))
            self.assertEqual(calls, [])

    def test_ea_install_without_content_id_opens_the_library(self):
        backend = object.__new__(app.TelegramBackend)
        backend.state_lock = threading.RLock()
        backend.provider_watches = set()
        backend.provider_games = {'ea':[{'source_id':'example','name':'Example'}]}
        with patch.object(app, 'open_ea_app_library') as open_ea, patch.object(app.threading, 'Thread'):
            backend.provider_action('ea','example','example','install')
        open_ea.assert_called_once_with()

    def test_epic_play_returns_silent_uri_without_starting_in_backend(self):
        backend = object.__new__(app.TelegramBackend)
        backend.state_lock = threading.RLock()
        backend.provider_games = {'epic':[{'source_id':'ns:id','launcher_id':'ns:id:app','name':'Example','installed':True}]}
        with patch.object(app,'provider_installed_state',return_value=True), patch.object(app,'_epic_exact_launcher_id',return_value='ns:id:app'), patch.object(app,'open_launcher_uri') as launch:
            result=backend.provider_action('epic','ns:id','ns:id:app','play')
        self.assertIn('action=launch&silent=true', result['launch_epic_uri'])
        launch.assert_not_called()

    def test_epic_play_uses_one_consistent_manifest_snapshot(self):
        backend = object.__new__(app.TelegramBackend)
        backend.state_lock = threading.RLock()
        backend.provider_games = {'epic': [{'source_id': 'ns:id', 'launcher_id': 'old', 'name': 'Example'}]}
        backend._set_provider_installed = lambda *args: None
        row = {'namespace': 'ns', 'catalog_id': 'id', 'app_name': 'real', 'path': r'C:\Games\Example'}
        with patch.object(app, 'epic_installed_games', return_value={('ns', 'id'): row}) as scan:
            result = backend.provider_action('epic', 'ns:id', 'old', 'play')
        scan.assert_called_once_with()
        self.assertIn('ns%3Aid%3Areal', result['launch_epic_uri'])
        self.assertEqual(result['launch_epic_dir'], row['path'])

    def test_epic_incomplete_snapshot_is_not_installed(self):
        items = {('ns', 'id'): {'installing': True}}
        self.assertFalse(app.provider_installed_state('epic', 'ns:id', '', items))

    def test_ea_prefers_game_over_anticheat_and_trial(self):
        with tempfile.TemporaryDirectory() as root:
            folder = Path(root)
            for name in ('EAAntiCheat.GameServiceLauncher.exe', 'FC27_Trial.exe', 'FC27_Showcase.exe', 'FC27.exe'):
                (folder / name).touch()
            self.assertEqual(app._ea_find_game_executable(folder).name, 'FC27.exe')

    def test_ubisoft_returns_validated_game_id_without_launching_in_backend(self):
        backend = object.__new__(app.TelegramBackend)
        backend.state_lock = threading.RLock()
        backend.provider_games = {'ubisoft': [{'source_id':'123', 'launcher_id':'456', 'name':'Example', 'installed':True}]}
        with patch.object(app, 'provider_installed_state', return_value=True), patch.object(app, 'open_launcher_uri') as launch:
            result = backend.provider_action('ubisoft', '123', '456', 'play')
        self.assertEqual(result['launch_ubisoft_id'], '456')
        launch.assert_not_called()

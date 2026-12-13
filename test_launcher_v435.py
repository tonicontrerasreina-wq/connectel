"""Regression coverage for topic isolation and explicit launcher actions."""

import json
import sys
import tempfile
import threading
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch

from test_telegram_v4_27 import app


def backend():
    result = app.TelegramBackend.__new__(app.TelegramBackend)
    result.state_lock = threading.RLock()
    result.config = {}
    result.items = []
    result.item_by_id = {}
    result.telegram_messages = {}
    result.game_summaries = {}
    result.library_generation = 0
    result.scanned_messages = 0
    result.scanning = False
    result.provider_watches = set()
    result._save_provider_cache_locked = Mock()
    return result


class TopicTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        sources = patch.object(app, 'enabled_vault_sources', return_value={'telegram'})
        sources.start()
        self.addCleanup(sources.stop)
        self.backend = backend()
        self.backend.config = {"source_chat": "Juegos Pirata", "source_topic": "Juegos"}
        self.group = SimpleNamespace(id=88, forum=True)
        self.topic = SimpleNamespace(id=42, title="Juegos")
        self.backend.client = AsyncMock()
        self.backend.client.get_dialogs.return_value = [
            SimpleNamespace(name="Videojuegos", is_group=True, is_channel=True, entity=SimpleNamespace(forum=True)),
            SimpleNamespace(name="🎮 Juegos Pirata", is_group=True, is_channel=True, entity=self.group),
        ]
        self.backend.client.return_value = SimpleNamespace(
            topics=[SimpleNamespace(id=44, title="Otros juegos"), self.topic],
        )
        self.backend._bind_telegram_live_updates = Mock()
        self.backend._start_scan_task = Mock()
        mocked_tl = SimpleNamespace(GetForumTopicsRequest=lambda **kwargs: SimpleNamespace(**kwargs))
        dependency = patch.dict(sys.modules, {"telethon.tl.functions.messages": mocked_tl})
        dependency.start()
        self.addCleanup(dependency.stop)

    async def test_exact_topic_is_used_to_read_forum_history(self):
        await self.backend._select_chat_automatically()
        request = self.backend.client.await_args.args[0]
        self.assertIs(request.peer, self.group)
        self.assertEqual(request.q, "Juegos")
        self.assertEqual(self.backend.topic_id, 42)

        async def history(*args, **kw):
            self.assertEqual(args, (self.group,))
            self.assertEqual(kw["reply_to"], 42)
            yield SimpleNamespace(id=60)

        self.backend.client.iter_messages = history
        self.backend._telegram_item_from_message = Mock(return_value=None)
        await self.backend.scan_library()
        self.assertIsNone(self.backend.error)
        self.assertEqual(self.backend.scanned_messages, 1)

    async def test_missing_topic_does_not_fall_back_to_group(self):
        self.backend.client.return_value = SimpleNamespace(topics=[])
        await self.backend._select_chat_automatically()
        self.assertEqual(self.backend.state, "no_chat")
        self.backend._start_scan_task.assert_not_called()
        self.backend._bind_telegram_live_updates.assert_not_called()

    async def test_renamed_closed_general_topic_is_used_for_history(self):
        general = SimpleNamespace(id=1, title="JUEGOS", closed=True)
        self.backend.client.return_value = SimpleNamespace(topics=[general])
        await self.backend._select_chat_automatically()
        self.assertEqual(self.backend.topic_id, 1)
        self.backend._start_scan_task.assert_called_once()

        async def history(entity, *, reply_to, limit, offset_id):
            self.assertIs(entity, self.group)
            self.assertEqual(reply_to, 1)
            yield SimpleNamespace(id=78)

        self.backend.client.iter_messages = history
        self.backend._telegram_item_from_message = Mock(return_value=None)
        await self.backend.scan_library()
        self.assertEqual(self.backend.scanned_messages, 1)

    async def test_general_live_updates_do_not_include_adjacent_topics(self):
        self.backend.entity = self.group
        self.backend.topic_id = 1
        convert = self.backend._telegram_item_from_message = Mock(return_value=None)
        adjacent = SimpleNamespace(reply_to=SimpleNamespace(forum_topic=True, reply_to_msg_id=52))
        general = SimpleNamespace(reply_to=None)
        await self.backend._on_new_telegram_message(SimpleNamespace(message=adjacent))
        await self.backend._on_new_telegram_message(SimpleNamespace(message=general))
        convert.assert_called_once_with(general)

    async def test_live_update_excludes_other_topics(self):
        self.backend.entity = self.group
        self.backend.topic_id = 42
        convert = self.backend._telegram_item_from_message = Mock(return_value=None)
        unrelated = SimpleNamespace(reply_to=SimpleNamespace(forum_topic=True, reply_to_top_id=43))
        direct = SimpleNamespace(reply_to=SimpleNamespace(forum_topic=True, reply_to_msg_id=42))
        await self.backend._on_new_telegram_message(SimpleNamespace(message=unrelated))
        await self.backend._on_new_telegram_message(SimpleNamespace(message=direct))
        convert.assert_called_once_with(direct)


class LauncherActionsTests(unittest.TestCase):
    def setUp(self):
        self.backend = backend()
        self.backend.provider_games = {
            "steam": [{"source_id": "123", "launcher_id": "123", "installed": True}],
            "ubisoft": [{"source_id": "51", "launcher_id": "52", "installed": True}],
            "epic": [{"source_id": "ns:cat", "launcher_id": "ns:cat:game", "installed": True}],
        }

    def test_open_installed_game_uses_provider_and_saved_identifier(self):
        # Play is dispatched by the native process so it survives backend exit.
        with tempfile.TemporaryDirectory() as folder:
            steam_dir = Path(folder)
            (steam_dir / 'steam.exe').touch()
            with (patch.object(app, 'provider_installed_state', return_value=True),
                  patch.object(app, 'find_steam_dir', return_value=steam_dir),
                  patch.object(app, 'epic_installed_games', return_value={}),
                  patch.object(app, 'open_launcher_uri') as open_uri):
                steam = self.backend.provider_action('steam', '123', 'unexpected-id', 'play')
                ubisoft = self.backend.provider_action('ubisoft', '51', 'unexpected-id', 'play')
                epic = self.backend.provider_action('epic', 'ns:cat', 'unexpected-id', 'play')
            self.assertEqual(steam['steam_appid'], '123')
            self.assertEqual(ubisoft['launch_ubisoft_id'], '52')
            self.assertEqual(epic['launch_epic_uri'], 'com.epicgames.launcher://apps/ns%3Acat%3Agame?action=launch&silent=true')
            open_uri.assert_not_called()

    def test_install_and_uninstall_are_separate_actions(self):
        for installed, action in [(False, "install"), (True, "uninstall")]:
            with (
                self.subTest(action=action),
                patch.object(app, "provider_installed_state", return_value=installed),
                patch.object(app, "find_steam_dir", return_value=True),
                patch.object(app, "open_launcher_uri") as open_uri,
                patch.object(app.threading, "Thread"),
            ):
                self.backend.provider_action("steam", "123", "", action)
                open_uri.assert_called_once_with(f"steam://{action}/123")

    def test_stale_and_unknown_games_do_not_launch(self):
        with (patch.object(app, "provider_installed_state", return_value=False),
              patch.object(app, "open_launcher_uri") as open_uri):
            with self.assertRaises(RuntimeError):
                self.backend.provider_action("steam", "123", "", "play")
            with self.assertRaises(ValueError):
                self.backend.provider_action("steam", "0", "", "uninstall")
            open_uri.assert_not_called()

    def test_ea_install_uses_real_content_id_and_falls_back_without_one(self):
        self.backend.provider_games['ea'] = [{
            'source_id': 'library:internal', 'name': 'Example Game',
            'content_id': 'EA.CONTENT-42', 'installed': False,
        }]
        with (patch.object(app, 'open_launcher_uri') as open_uri,
              patch.object(app, 'open_ea_app_library') as open_library,
              patch.object(app.threading, 'Thread')):
            self.backend.provider_action('ea', 'library:internal', '', 'install')
            open_uri.assert_called_once_with('origin2://game/launch?offerIds=EA.CONTENT-42&autoDownload=1')
            open_library.assert_not_called()
            self.backend.provider_games['ea'][0]['content_id'] = ''
            self.backend.provider_action('ea', 'library:internal', '', 'install')
            open_library.assert_called_once()

    def test_ea_uninstall_runs_registered_command_for_selected_game(self):
        with tempfile.TemporaryDirectory() as folder:
            self.backend.provider_games['ea'] = [{
                'source_id': 'ea:internal', 'name': 'Example Game',
                'installed': True, 'install_path': folder,
            }]
            command = '"C:\\Games\\Example Game\\uninstall.exe" /remove'
            with (patch.object(app, 'APP_DIR', Path(folder)),
                  patch.object(app, 'registered_game_uninstaller', return_value=command) as lookup,
                  patch.object(app, 'shell_execute_command_line') as execute,
                  patch.object(app.threading, 'Thread')):
                self.backend.provider_action('ea', 'ea:internal', '', 'uninstall')
            lookup.assert_called_once()
            execute.assert_called_once_with(command)
            self.assertEqual(json.loads((Path(folder) / 'ea_library_titles.json').read_text(encoding='utf-8')), ['Example Game'])

    def test_epic_uninstall_never_uses_installer_uri(self):
        command = '"C:\\Games\\Example\\uninstall.exe" /remove'
        with (patch.object(app, 'provider_installed_state', return_value=True),
              patch.object(app, 'epic_installed_games', return_value={}),
              patch.object(app, 'registered_game_uninstaller', return_value=command),
              patch.object(app, 'shell_execute_command_line') as execute,
              patch.object(app, 'open_launcher_uri') as open_uri,
              patch.object(app.threading, 'Thread')):
            self.backend.provider_action('epic', 'ns:cat', '', 'uninstall')
            execute.assert_called_once_with(command)
            open_uri.assert_not_called()

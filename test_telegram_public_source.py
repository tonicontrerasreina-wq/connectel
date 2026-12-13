"""Offline coverage for selecting a public Telegram channel by link."""
import asyncio
import sys
import threading
import types
import unittest
from unittest.mock import patch
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from test_telegram_v4_27 import app


class PublicTelegramSourceTests(unittest.TestCase):
    def test_extracts_public_usernames_and_rejects_invite_links(self):
        for value in (
            "@connectel_telegram",
            "t.me/connectel_telegram",
            "https://t.me/connectel_telegram",
            "https://t.me/s/connectel_telegram",
        ):
            with self.subTest(value=value):
                self.assertEqual(app.telegram_public_username(value), "connectel_telegram")
        self.assertEqual(app.telegram_public_username("https://t.me/+vdzYSt_7YbJiN2U0"), "")
        self.assertEqual(app.telegram_public_username("https://t.me/c/123/45"), "")
        self.assertEqual(app.telegram_public_username("Juegos Pirata"), "")

    def test_public_channel_resolves_without_dialog_membership_or_desktop(self):
        entity = types.SimpleNamespace(
            id=123, title="Connectel", broadcast=False, megagroup=True,
            forum=False, participants_count=5,
        )

        class Client:
            def __init__(self):
                self.resolved = []

            async def get_entity(self, username):
                self.resolved.append(username)
                return entity

            async def get_dialogs(self):
                raise AssertionError("Public source should not require a joined dialog")

        backend = app.TelegramBackend.__new__(app.TelegramBackend)
        backend.config = {"source_chat": "https://t.me/connectel_telegram", "source_topic": ""}
        backend.client = Client()
        backend.state_lock = threading.RLock()
        backend.state = "starting"
        backend.error = None
        backend.dialog = backend.entity = None
        backend.topic_id = None
        backend.topic_name = ""
        backend.chat_count = 0
        backend._bind_telegram_live_updates = lambda: None
        backend._start_scan_task = lambda: None

        asyncio.run(backend._select_chat_automatically())

        self.assertEqual(backend.client.resolved, ["connectel_telegram"])
        self.assertEqual(backend.state, "ready")
        self.assertEqual(backend.entity, entity)
        self.assertEqual(backend.dialog.name, "Connectel")
        self.assertTrue(backend.dialog.is_group)

    def test_public_forum_topic_is_selected_by_name(self):
        entity = types.SimpleNamespace(
            id=123, title="Connectel", broadcast=False, megagroup=True,
            forum=True, participants_count=5,
        )
        topic = types.SimpleNamespace(id=8, title="Juegos")

        class Request:
            def __init__(self, **kwargs):
                self.kwargs = kwargs

        class Client:
            async def get_entity(self, username):
                self.username = username
                return entity

            async def get_dialogs(self):
                raise AssertionError("Public source should not require a joined dialog")

            async def __call__(self, request):
                self.request = request
                return types.SimpleNamespace(topics=[topic])

        modules = {
            "telethon.tl": types.ModuleType("telethon.tl"),
            "telethon.tl.functions": types.ModuleType("telethon.tl.functions"),
            "telethon.tl.functions.messages": types.ModuleType("telethon.tl.functions.messages"),
        }
        modules["telethon.tl.functions.messages"].GetForumTopicsRequest = Request
        backend = app.TelegramBackend.__new__(app.TelegramBackend)
        backend.config = {"source_chat": "@connectel_telegram", "source_topic": "juegos"}
        backend.client = Client()
        backend.state_lock = threading.RLock()
        backend.state = "starting"
        backend.error = None
        backend.dialog = backend.entity = None
        backend.topic_id = None
        backend.topic_name = ""
        backend.chat_count = 0
        backend._bind_telegram_live_updates = lambda: None
        backend._start_scan_task = lambda: None

        with patch.dict(sys.modules, modules):
            asyncio.run(backend._select_chat_automatically())

        self.assertEqual(backend.state, "ready")
        self.assertEqual(backend.topic_id, 8)
        self.assertEqual(backend.topic_name, "Juegos")

    def test_blank_source_preferences_use_public_catalog_defaults(self):
        backend = app.TelegramBackend.__new__(app.TelegramBackend)
        backend.config = {}
        self.assertEqual(backend.telegram_source_preferences(), ("@connectel_telegram", "juegos"))
        backend.config = {"source_chat": "", "source_topic": ""}
        self.assertEqual(backend.telegram_source_preferences(), ("@connectel_telegram", ""))


if __name__ == "__main__":
    unittest.main()

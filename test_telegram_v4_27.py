"""Local, offline tests: no account, session, Telegram messages or login needed."""
import ast
import asyncio
import importlib.util
import sys
import tempfile
import types
import unittest
import threading
import os
import json
import time
from unittest.mock import patch
from pathlib import Path


class FloodWaitError(Exception):
    pass


fake_telethon = types.ModuleType("telethon")
fake_telethon.TelegramClient = object
fake_telethon.errors = types.SimpleNamespace(FloodWaitError=FloodWaitError)
fake_telethon.events = types.SimpleNamespace()
sys.modules["telethon"] = fake_telethon

script_dir = Path(__file__).resolve().parent
sys.path.insert(0, str(script_dir))
spec = importlib.util.spec_from_file_location("telegram_v427", script_dir / "telegram_downloader.py")
app = importlib.util.module_from_spec(spec)
spec.loader.exec_module(app)


class FakeFile:
    def __init__(self, name, size):
        self.name = name
        self.size = size
        self.mime_type = "application/zip"


class FakeMessage:
    def __init__(self, filename, caption, size):
        self.file = FakeFile(filename, size)
        self.message = caption
        self.id = 101
        self.date = None
        self.document = object()
        self.photo = None
        self.video = None
        self.voice = None
        self.audio = None


class FakeClient:
    def __init__(self, payload, parallel_supported=True):
        self.data = payload
        self.parallel_supported = parallel_supported
        self.serial_calls = 0
        self.lanes = []

    async def iter_download(self, message, *, offset=0, stride=None, request_size=None,
                            chunk_size=None, file_size=None, limit=None):
        self.lanes.append(offset)
        if not self.parallel_supported:
            raise RuntimeError("Servidor no admite las descargas paralelas")
        assert request_size == app.TELEGRAM_CHUNK_BYTES
        assert chunk_size == app.TELEGRAM_CHUNK_BYTES
        assert file_size == len(self.data)
        while offset < len(self.data):
            yield self.data[offset:offset + chunk_size]
            await asyncio.sleep(0)
            offset += stride

    async def download_media(self, message, *, file, progress_callback):
        self.serial_calls += 1
        Path(file).write_bytes(self.data)
        progress_callback(len(self.data), len(self.data))


class TelegramV427Tests(unittest.TestCase):
    def test_tdlib_preserves_preexisting_cache(self):
        import tdlib_download
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            directory = root / app.APP_NAME / "tdlib"
            directory.mkdir(parents=True)
            (directory / "linked").write_bytes(b"")
            (directory / "database-key.dat").write_bytes(b"test")
            cached = root / "cached"
            cached.write_bytes(b"test")
            calls = []
            class Native:
                def __init__(self, *args): pass
                def authorize(self, *args, **kwargs): pass
                def request(self, method, **kwargs):
                    calls.append(method)
                    return {"id": 42}
                def chat_document(self, *args):
                    return {"id": 1, "local": {"downloaded_size": 1}}
                def download(self, *args): return cached
                def close(self): pass
            message = types.SimpleNamespace(id=1, peer_id=types.SimpleNamespace(channel_id=2))
            with patch.dict(os.environ, {"LOCALAPPDATA": str(root)}), \
                    patch.object(tdlib_download, "TdlibClient", Native), \
                    patch.object(app, "dpapi_unprotect", return_value=b"key"), \
                    patch.object(app, "APP_DIR", root):
                result = app._download_with_tdlib(1, "hash", 42, message, root / "out",
                                                   app.TELEGRAM_PIPELINE_MIN_BYTES, lambda *_: None)
            self.assertTrue(result)
            self.assertNotIn("deleteFile", calls)
            self.assertEqual((root / "out").read_bytes(), b"test")

    def test_tdlib_keeps_new_cache_when_publishing_fails(self):
        import tdlib_download
        import errno
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            directory = root / app.APP_NAME / 'tdlib'
            directory.mkdir(parents=True)
            (directory / 'linked').write_bytes(b'')
            (directory / 'database-key.dat').write_bytes(b'test')
            cached = root / 'cached'
            cached.write_bytes(b'test')
            calls = []
            class Native:
                def __init__(self, *args): pass
                def authorize(self, *args, **kwargs): pass
                def request(self, method, **kwargs):
                    calls.append(method)
                    return {'id': 42}
                def chat_document(self, *args): return {'id': 1, 'local': {}}
                def download(self, *args): return cached
                def close(self): pass
            def publish():
                raise OSError(errno.ENOSPC, 'full')
            message = types.SimpleNamespace(id=1, peer_id=types.SimpleNamespace(channel_id=2))
            with patch.dict(os.environ, {'LOCALAPPDATA': str(root)}), \
                    patch.object(tdlib_download, 'TdlibClient', Native), \
                    patch.object(app, 'dpapi_unprotect', return_value=b'key'), patch.object(app, 'APP_DIR', root):
                with self.assertRaises(OSError):
                    app._download_with_tdlib(1, 'hash', 42, message, root / 'out',
                                             app.TELEGRAM_PIPELINE_MIN_BYTES, lambda *_: None, publish)
                with patch.object(app.shutil, 'copyfile', side_effect=OSError(errno.ENOSPC, 'full')):
                    with self.assertRaises(OSError):
                        app._download_with_tdlib(1, 'hash', 42, message, root / 'out',
                                                 app.TELEGRAM_PIPELINE_MIN_BYTES, lambda *_: None, lambda: None)
            self.assertNotIn('deleteFile', calls)
            self.assertTrue(cached.exists())
    def test_custom_limit_rejects_unknown_file_size(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({
                "download_mode": "custom", "download_limit_kib": 1024,
            }), encoding="utf8")
            with patch.object(app, "APP_DIR", root):
                with self.assertRaisesRegex(RuntimeError, "tamaño"):
                    asyncio.run(app.download_telegram_media(FakeClient(b""), FakeMessage("x", "x", 0),
                        root / "x.part", 0, lambda *_: None))
            self.assertFalse((root / "x.part").exists())
    def test_flood_wait_during_parallel_download_is_not_retried(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE")
        payload = b"f" * (5 * 1024 * 1024)
        class Limited(FakeClient):
            async def iter_download(self, message, **kwargs):
                raise FloodWaitError()
                yield b""
        client = Limited(payload)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"download_mode": "turbo"}), encoding="utf8")
            with patch.object(app, "APP_DIR", root), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "2"}):
                with self.assertRaises(FloodWaitError):
                    asyncio.run(app.download_telegram_media(client, FakeMessage("x.zip", "x", len(payload)),
                        root / "x.part", len(payload), lambda *_: None))
            self.assertEqual(client.serial_calls, 0)
    def test_worker_count_respects_safe_bounds(self):
        with patch.dict(os.environ, {"TV_DOWNLOAD_WORKERS": "999"}):
            self.assertEqual(app._telegram_worker_count(1024**3), 8)
        with patch.dict(os.environ, {"TV_DOWNLOAD_WORKERS": "0"}):
            self.assertEqual(app._telegram_worker_count(1024**3), 1)

    def test_flood_wait_does_not_trigger_transient_retry(self):
        calls = []
        async def limited(*args):
            calls.append(1)
            raise FloodWaitError()
        async def no_wait(seconds):
            self.fail("Flood wait was retried as a network error")
        with patch.object(app, "download_telegram_media", limited):
            with self.assertRaises(FloodWaitError):
                asyncio.run(app.retry_telegram_media(None, None, None, 0, None, threading.Event(), no_wait))
        self.assertEqual(len(calls), 1)

    def test_flood_wait_with_valid_duration_is_respected_then_resumed(self):
        attempts, sleeps, waits = [], [], []
        async def transfer(*args):
            attempts.append(1)
            if len(attempts) == 1:
                error = FloodWaitError()
                error.seconds = 3
                raise error
            return 'complete'
        async def sleep(seconds):
            sleeps.append(seconds)
        def progress(*args):
            pass
        progress.waiting = waits.append
        with patch.object(app, 'download_telegram_media', transfer):
            result = asyncio.run(app.retry_telegram_media(None, None, None, 0, progress, threading.Event(), sleep))
        self.assertEqual(result, 'complete')
        self.assertEqual(sleeps, [1, 1, 1])
        self.assertEqual(waits, [3])
        self.assertEqual(len(attempts), 2)

    def test_repeated_flood_wait_uses_one_connection_then_stops(self):
        attempts, waits = [], []
        async def transfer(*args, **kwargs):
            attempts.append(app._telegram_worker_override.get())
            error = FloodWaitError()
            error.seconds = 8
            raise error
        async def sleep(seconds):
            waits.append(seconds)
        with patch.object(app, "download_telegram_media", transfer):
            with self.assertRaisesRegex(RuntimeError, "Telegram sigue limitando"):
                asyncio.run(app.retry_telegram_media(None, None, None, 0, None,
                                                     threading.Event(), sleep))
        self.assertEqual(attempts, [None, 1, 1])
        self.assertEqual(len(waits), 16)

    def test_flood_cooldown_download_uses_single_lane(self):
        payload = b"f" * (5 * 1024 * 1024)
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            counts = []
            token = app._telegram_worker_override.set(1)
            try:
                with patch.object(app, "APP_DIR", root):
                    asyncio.run(app.download_telegram_media(
                        FakeClient(payload), FakeMessage("x.zip", "x", len(payload)),
                        root / "x.part", len(payload), lambda *_: None, counts.append))
            finally:
                app._telegram_worker_override.reset(token)
            self.assertEqual(max(counts), 1)
            self.assertEqual((root / "x.part").read_bytes(), payload)

    def test_flood_wait_can_be_cancelled_before_retry(self):
        cancel = threading.Event()
        attempts = []
        async def transfer(*args):
            attempts.append(1)
            error = FloodWaitError()
            error.seconds = 5
            raise error
        async def sleep(seconds):
            cancel.set()
        with patch.object(app, 'download_telegram_media', transfer):
            with self.assertRaises(asyncio.CancelledError):
                asyncio.run(app.retry_telegram_media(None, None, None, 0, None, cancel, sleep))
        self.assertEqual(len(attempts), 1)

    def test_network_outage_can_recover_after_multiple_attempts(self):
        attempts, waits = [], []
        async def transfer(*args):
            attempts.append(1)
            if len(attempts) <= 5:
                raise ConnectionError('offline')
            return 'complete'
        async def sleep(seconds):
            pass
        def progress(*args):
            pass
        progress.network_waiting = waits.append
        with patch.object(app, 'download_telegram_media', transfer):
            result = asyncio.run(app.retry_telegram_media(None, None, None, 0, progress, threading.Event(), sleep))
        self.assertEqual(result, 'complete')
        self.assertEqual(waits, [1, 2, 4, 8, 16])

    def test_disk_full_does_not_retry_as_network_outage(self):
        import errno
        attempts = []
        async def transfer(*args):
            attempts.append(1)
            raise OSError(errno.ENOSPC, 'full')
        async def sleep(seconds):
            self.fail('Disk failure should not enter network retry')
        with patch.object(app, 'download_telegram_media', transfer):
            with self.assertRaises(OSError):
                asyncio.run(app.retry_telegram_media(None, None, None, 0, None, threading.Event(), sleep))
        self.assertEqual(len(attempts), 1)

    def test_expired_reference_is_refreshed_only_for_same_document(self):
        class Expired(Exception):
            pass
        old = types.SimpleNamespace(id=8, peer_id='chat', document=types.SimpleNamespace(id=42), file=types.SimpleNamespace(size=16))
        fresh = types.SimpleNamespace(id=8, peer_id='chat', document=types.SimpleNamespace(id=42), file=types.SimpleNamespace(size=16))
        changed = types.SimpleNamespace(id=8, peer_id='chat', document=types.SimpleNamespace(id=43), file=types.SimpleNamespace(size=16))
        class Client:
            def __init__(self, value): self.value = value
            async def get_messages(self, peer, ids):
                self.assertions = (peer, ids)
                return self.value
        seen = []
        async def transfer(client, message, *args):
            seen.append(message)
            if len(seen) == 1:
                raise Expired()
            return 'complete'
        with patch.object(app, 'TELEGRAM_REFERENCE_EXPIRED', (Expired,)), patch.object(app, 'download_telegram_media', transfer):
            result = asyncio.run(app.retry_telegram_media(Client(fresh), old, None, 16, None, threading.Event()))
        self.assertEqual(result, 'complete')
        self.assertIs(seen[-1], fresh)
        seen.clear()
        with patch.object(app, 'TELEGRAM_REFERENCE_EXPIRED', (Expired,)), patch.object(app, 'download_telegram_media', transfer):
            with self.assertRaisesRegex(RuntimeError, 'cambió'):
                asyncio.run(app.retry_telegram_media(Client(changed), old, None, 16, None, threading.Event()))
        self.assertEqual(len(seen), 1)

    def test_expired_reference_keeps_verified_ranges_without_serial_restart(self):
        class Expired(Exception):
            pass
        payload = b'r' * (6 * 1024 * 1024)
        class Expiring(FakeClient):
            async def iter_download(self, message, **kwargs):
                if kwargs['offset'] >= 2 * 1024 * 1024:
                    raise Expired()
                async for chunk in super().iter_download(message, **kwargs):
                    yield chunk
        client = Expiring(payload)
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            path = root / 'archive.part'
            with patch.object(app, 'APP_DIR', root), patch.object(app, 'TELEGRAM_REFERENCE_EXPIRED', (Expired,)), \
                    patch.dict(os.environ, {'TV_DOWNLOAD_WORKERS': '1'}, clear=False):
                with self.assertRaises(Expired):
                    asyncio.run(app.download_telegram_media(client, FakeMessage('x.zip', 'x', len(payload)),
                                                            path, len(payload), lambda *_: None))
                self.assertTrue(app.download_identity_path(path, 'resume').is_file())
                self.assertEqual(client.serial_calls, 0)

    def test_custom_limit_applies_to_real_transfer_flow(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE")
        payload = b"l" * (2 * 1024 * 1024)
        client = FakeClient(payload)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({
                "download_mode": "custom", "download_connections": 2, "download_limit_kib": 2048,
            }), encoding="utf8")
            begin = time.monotonic()
            with patch.object(app, "APP_DIR", root), patch.dict(os.environ, {"CONNECTEL_EXECUTABLE": executable}):
                asyncio.run(app.download_telegram_media(client, FakeMessage("x.zip", "x", len(payload)),
                    root / "x.part", len(payload), lambda *_: None))
            self.assertGreaterEqual(time.monotonic() - begin, 0.9)
            self.assertEqual((root / "x.part").read_bytes(), payload)
    def test_rate_limit_is_shared_and_cancel_check_runs(self):
        now = [0.0]
        checks = []
        async def sleep(seconds):
            now[0] += seconds
            await asyncio.sleep(0)
        async def run():
            limiter = app.DownloadRateLimiter(1024, clock=lambda: now[0], sleep=sleep,
                                               check=lambda: checks.append(now[0]))
            await asyncio.gather(limiter.acquire(1024), limiter.acquire(1024))
        asyncio.run(run())
        self.assertAlmostEqual(now[0], 2.0)
        self.assertGreaterEqual(len(checks), 2)

    def test_rate_limit_checks_cancellation_while_waiting(self):
        now = [0.0]
        async def sleep(seconds):
            now[0] += seconds
        def cancel():
            raise asyncio.CancelledError()
        async def run():
            limiter = app.DownloadRateLimiter(1024, clock=lambda: now[0], sleep=sleep, check=cancel)
            await limiter.acquire(1024 * 60)
        with self.assertRaises(asyncio.CancelledError):
            asyncio.run(run())
        self.assertLessEqual(now[0], .25)

    def test_turbo_drives_real_go_controller_and_finishes_verified_ranges(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE to the built Connectel executable")
        payload = b"x" * (33 * 1024 * 1024)
        client = FakeClient(payload)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"turbo_download": True}), encoding="utf8")
            telemetry = []
            with patch.object(app, "APP_DIR", root), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "4"}):
                asyncio.run(app.download_telegram_media(client, FakeMessage("x.zip", "x", len(payload)),
                    root / "x.part", len(payload), lambda *_: None, telemetry.append))
            self.assertEqual((root / "x.part").read_bytes(), payload)
            # This simulated client is one connection shared by all requests.
            self.assertEqual(max(telemetry), 1)
            self.assertGreaterEqual(len(client.lanes), 5)
            self.assertEqual(telemetry[-1], 0)

    def test_turbo_interruption_keeps_finished_blocks(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE to the built Connectel executable")
        payload = b"z" * (33 * 1024 * 1024)
        class Interrupted(FakeClient):
            async def iter_download(self, message, **kwargs):
                if kwargs["offset"] >= 16 * 1024 * 1024:
                    raise ConnectionError("offline")
                async for chunk in super().iter_download(message, **kwargs):
                    yield chunk
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"turbo_download": True}), encoding="utf8")
            path = root / "x.part"
            with patch.object(app, "APP_DIR", root), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "4"}):
                with self.assertRaises(ConnectionError):
                    asyncio.run(app.download_telegram_media(Interrupted(payload), FakeMessage("x.zip", "x", len(payload)),
                        path, len(payload), lambda *_: None))
                retry = FakeClient(payload)
                asyncio.run(app.download_telegram_media(retry, FakeMessage("x.zip", "x", len(payload)),
                    path, len(payload), lambda *_: None))
            self.assertEqual(path.read_bytes(), payload)
            self.assertNotIn(0, retry.lanes)
            self.assertNotIn(8 * 1024 * 1024, retry.lanes)

    def test_turbo_recovers_from_one_transient_error(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE")
        payload = b"r" * (33 * 1024 * 1024)
        class Once(FakeClient):
            failed = False
            async def iter_download(self, message, **kwargs):
                if not self.failed:
                    self.failed = True
                    raise ConnectionError("temporary")
                async for chunk in super().iter_download(message, **kwargs):
                    yield chunk
        client = Once(payload)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"download_mode": "turbo"}), encoding="utf8")
            with patch.object(app, "APP_DIR", root), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "4"}):
                asyncio.run(app.download_telegram_media(client, FakeMessage("x.zip", "x", len(payload)),
                    root / "x.part", len(payload), lambda *_: None))
            self.assertTrue(client.failed)
            self.assertEqual((root / "x.part").read_bytes(), payload)

    def test_turbo_reduces_connections_after_network_failure(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE")
        payload = b"q" * (65 * 1024 * 1024)
        events = []
        class Connection(FakeClient):
            session, api_id, api_hash = object(), 1, "test"
            async def iter_download(self, message, **kwargs):
                if not events and kwargs["offset"] >= 16 * 1024 * 1024:
                    events.append("failed")
                    raise ConnectionError("temporary")
                async for chunk in super().iter_download(message, **kwargs):
                    yield chunk
            async def disconnect(self):
                pass
        primary = Connection(payload)
        async def connect(_):
            return Connection(payload)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"download_mode": "turbo"}), encoding="utf8")
            counts = []
            def telemetry(n):
                counts.append((bool(events), n))
            with patch.object(app, "APP_DIR", root), patch.object(app, "_telegram_extra_client", connect), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "4"}):
                asyncio.run(app.download_telegram_media(primary, FakeMessage("x.zip", "x", len(payload)),
                    root / "x.part", len(payload), lambda *_: None, telemetry))
            self.assertTrue(events)
            self.assertGreaterEqual(max(n for failed, n in counts if not failed), 2)
            after_failure = [n for failed, n in counts if failed]
            first_idle = after_failure.index(0)
            retry_counts = after_failure[first_idle + 1:]
            retry_idle = retry_counts.index(0)
            self.assertLessEqual(max(retry_counts[:retry_idle]), 2)
            self.assertEqual((root / "x.part").read_bytes(), payload)

    def test_turbo_opens_and_counts_distinct_connections(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE to the built Connectel executable")
        payload = b"c" * (65 * 1024 * 1024)
        class Connection(FakeClient):
            session, api_id, api_hash = object(), 1, "test"
            async def disconnect(self):
                self.closed = True
        primary = Connection(payload)
        created = []
        async def connect(_):
            c = Connection(payload)
            c.closed = False
            created.append(c)
            return c
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"turbo_download": True}), encoding="utf8")
            counts = []
            with patch.object(app, "APP_DIR", root), patch.object(app, "_telegram_extra_client", connect), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "4"}):
                asyncio.run(app.download_telegram_media(primary, FakeMessage("x.zip", "x", len(payload)),
                    root / "x.part", len(payload), lambda *_: None, counts.append))
            # Auto Max intentionally backs off when additional connections
            # don't improve measured throughput; the exact peak is not fixed.
            self.assertGreaterEqual(max(counts), 2)
            self.assertLessEqual(max(counts), 4)
            self.assertGreaterEqual(len(created), max(counts) - 1)
            self.assertEqual(counts[-1], 0)
            self.assertTrue(all(c.closed for c in created))
            self.assertEqual((root / "x.part").read_bytes(), payload)

    def test_turbo_keeps_connections_bounded_between_waves(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE to the built executable")
        payload = b"v" * (65 * 1024 * 1024)
        class Connection(FakeClient):
            session, api_id, api_hash = object(), 1, "test"
            async def disconnect(self):
                self.closed = True
        primary = Connection(payload)
        created = []
        async def connect(_):
            c = Connection(payload)
            c.closed = False
            created.append(c)
            return c
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"download_mode": "turbo"}), encoding="utf8")
            with patch.object(app, "APP_DIR", root), patch.object(app, "_telegram_extra_client", connect), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "4"}):
                asyncio.run(app.download_telegram_media(primary, FakeMessage("x.zip", "x", len(payload)),
                    root / "x.part", len(payload), lambda *_: None))
            # Adaptive Turbo may finish before it needs all four lanes. It
            # must not create another client for every measurement window.
            self.assertGreaterEqual(len(created), 1)
            self.assertLessEqual(len(created), 3)
            self.assertTrue(all(c.closed for c in created))
            self.assertEqual((root / "x.part").read_bytes(), payload)

    def test_turbo_schedules_next_range_without_waiting_for_slow_peer(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE")
        payload = b"q" * (41 * 1024 * 1024)
        events = []
        class Uneven(FakeClient):
            async def iter_download(self, message, **kwargs):
                offset = kwargs['offset']
                events.append(('start', offset))
                if offset == 0:
                    await asyncio.sleep(.5)
                    events.append(('slow-ready', offset))
                async for chunk in super().iter_download(message, **kwargs):
                    yield chunk
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / 'vault-preferences.json').write_text(json.dumps({'download_mode': 'turbo'}), encoding='utf8')
            with patch.object(app, 'APP_DIR', root), patch.dict(os.environ, {
                    'CONNECTEL_EXECUTABLE': executable, 'TV_DOWNLOAD_WORKERS': '4'}):
                asyncio.run(app.download_telegram_media(Uneven(payload), FakeMessage('x.zip', 'x', len(payload)),
                            root / 'x.part', len(payload), lambda *_: None))
            self.assertLess(events.index(('start', 32 * 1024 * 1024)), events.index(('slow-ready', 0)))
            self.assertEqual((root / 'x.part').read_bytes(), payload)
    def test_turbo_keeps_half_received_blocks_after_a_drop(self):
        executable = os.environ.get("CONNECTEL_TEST_EXECUTABLE")
        if not executable:
            self.skipTest("Set CONNECTEL_TEST_EXECUTABLE")
        section = 8 * 1024 * 1024
        payload = b"".join(bytes([n]) * (1024 * 1024) for n in range(33))
        class Dropped(FakeClient):
            online = False
            async def iter_download(self, message, **kwargs):
                received = 0
                async for chunk in super().iter_download(message, **kwargs):
                    if not self.online and kwargs["offset"] >= section and received >= 4 * 1024 * 1024:
                        raise ConnectionError("offline")
                    received += len(chunk)
                    yield chunk
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "vault-preferences.json").write_text(json.dumps({"download_mode": "turbo"}), encoding="utf8")
            path = root / "x.part"
            client = Dropped(payload)
            def transfer():
                asyncio.run(app.download_telegram_media(client, FakeMessage("x.zip", "x", len(payload)),
                            path, len(payload), lambda *_: None))
            with patch.object(app, "APP_DIR", root), patch.dict(os.environ, {
                    "CONNECTEL_EXECUTABLE": executable, "TV_DOWNLOAD_WORKERS": "2"}):
                real_sleep = asyncio.sleep
                with patch.object(app.asyncio, "sleep", lambda seconds: real_sleep(0)):
                    try:
                        transfer()
                    except ConnectionError:
                        client.lanes.clear()
                        client.online = True
                        transfer()
            self.assertEqual(path.read_bytes(), payload)
            self.assertTrue(any(offset % section for offset in client.lanes), client.lanes)
            self.assertNotIn(str(path), app._telegram_partial_blocks)

    def test_transient_network_retry_and_cancellation(self):
        calls = []
        async def transfer(*args):
            calls.append(1)
            if len(calls) < 3:
                raise ConnectionError("offline")
        async def no_wait(seconds):
            pass
        with patch.object(app, "download_telegram_media", transfer):
            asyncio.run(app.retry_telegram_media(None, None, None, 0, None, threading.Event(), no_wait))
        self.assertEqual(len(calls), 3)
        cancelled = threading.Event()
        cancelled.set()
        with self.assertRaises(asyncio.CancelledError):
            asyncio.run(app.retry_telegram_media(None, None, None, 0, None, cancelled, no_wait))

    def test_telethon_unsuccessful_request_is_retried(self):
        attempts = []
        async def transfer(*args, **kwargs):
            attempts.append(1)
            if len(attempts) < 3:
                raise ValueError("Request was unsuccessful 5 time(s)")
        async def no_wait(seconds):
            pass
        with patch.object(app, "download_telegram_media", transfer):
            asyncio.run(app.retry_telegram_media(None, None, None, 0, None,
                                                 threading.Event(), no_wait))
        self.assertEqual(len(attempts), 3)
    def test_caption_overrides_bad_archive_name(self):
        cases = [
            ("fnaf_doom_00.rar", "🎮 Five Nights at Freddy's: The Doom Project", "Five Nights at Freddy's: The Doom Project"),
            ("upload_001.zip", "Juego: Five Nights at Freddy's 2", "Five Nights at Freddy's 2"),
            ("FNAF.part01.rar", "# Five Nights at Freddy's: Into the Pit", "Five Nights at Freddy's: Into the Pit"),
            ("archive_0.rar", "Descarga\nTítulo: Doom 3", "Doom 3"),
            ("FNAF.part03.rar", "https://example.com\nContraseña: demo", "FNAF"),
            ("Portal.2.part02.rar", "", "Portal 2"),
        ]
        for filename, caption, expected in cases:
            with self.subTest(filename=filename, caption=caption):
                actual, _ = app.infer_game_group(filename, caption)
                self.assertEqual(actual, expected)

    def test_part_number_preserved_from_file(self):
        self.assertEqual(app.infer_game_group("random.part03.rar", "Juego: Halo: Reach"), ("Halo: Reach", 3))

    def test_message_group_uses_caption(self):
        message = FakeMessage("Some.Release.0001.7z", "🎮 Five Nights at Freddy's: Help Wanted", 123)
        item = app.TelegramBackend._telegram_item_from_message(app.TelegramBackend.__new__(app.TelegramBackend), message)
        self.assertEqual(item['game'], "Five Nights at Freddy's: Help Wanted")

    def test_parallel_binary_exact(self):
        payload = bytes(i % 251 for i in range(4 * 1024 * 1024 + 417))
        client = FakeClient(payload)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / "game.part"
            progress = []
            asyncio.run(app.download_telegram_media(client, FakeMessage("game.7z", "Game", len(payload)),
                                                   path, len(payload), lambda now, total: progress.append((now,total))))
            self.assertEqual(path.read_bytes(), payload)
            self.assertGreaterEqual(len(client.lanes), 2)
            self.assertEqual(client.serial_calls, 0)
            self.assertEqual(progress[-1], (len(payload), len(payload)))

    def test_safe_fallback(self):
        payload = b"abc123" * (1024 * 1024)
        client = FakeClient(payload, parallel_supported=False)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / "game.part"
            asyncio.run(app.download_telegram_media(client, FakeMessage("game.zip", "Game", len(payload)),
                                                   path, len(payload), lambda now, total: None))
            self.assertEqual(path.read_bytes(), payload)
            self.assertEqual(client.serial_calls, 1)

    def test_small_uses_normal_download(self):
        payload = b"test" * 200
        client = FakeClient(payload)
        with tempfile.TemporaryDirectory() as td:
            path = Path(td) / "small.part"
            asyncio.run(app.download_telegram_media(client, FakeMessage("small.rar", "Game", len(payload)),
                                                   path, len(payload), lambda now, total: None))
            self.assertEqual(path.read_bytes(), payload)
            self.assertEqual(client.serial_calls, 1)

if __name__ == '__main__':
    unittest.main(verbosity=2)

import tempfile
import asyncio
import unittest
from pathlib import Path

from tdlib_download import TdlibClient


class NativeDownloadTests(unittest.TestCase):
    def test_request_can_cancel_without_an_update_event(self):
        client = TdlibClient.__new__(TdlibClient)
        client.send = lambda *_args, **_kwargs: 1
        client.receive = lambda *_args: None
        with self.assertRaises(asyncio.CancelledError):
            client.request('downloadFile', timeout=10, cancel_check=lambda: True)

    def test_document_from_another_size_is_rejected(self):
        client = TdlibClient.__new__(TdlibClient)
        client.request = lambda *_args, **_params: {
            "message": {"content": {"@type": "messageDocument",
                                    "document": {"document": {"size": 99}}}},
        }
        with self.assertRaises(ValueError):
            client.chat_document(1234, 5, 100)

    def test_existing_file_outside_the_native_cache_is_rejected(self):
        client = TdlibClient.__new__(TdlibClient)
        with tempfile.TemporaryDirectory() as folder:
            base = Path(folder)
            client.files_dir = base / "cache"
            client.files_dir.mkdir()
            wrong_path = base / "other.bin"
            wrong_path.write_bytes(b"abc")
            client.request = lambda *_args, **_params: {
                "local": {"is_downloading_completed": True, "path": str(wrong_path)},
            }
            with self.assertRaises(IOError):
                client.download({"id": 7}, 3, lambda *_: None)

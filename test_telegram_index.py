import threading
import unittest

from test_telegram_v4_27 import app


class TelegramFileIndexTests(unittest.TestCase):
    def test_caption_on_later_page_reindexes_existing_file_and_leaves_other_games(self):
        backend = app.TelegramBackend.__new__(app.TelegramBackend)
        backend.items, backend.item_by_id, backend.game_summaries = [], {}, {}
        backend.state_lock = threading.RLock()
        backend.library_generation = 0
        backend._ingest_telegram_items([{"id": 31, "name": "archive.part1.rar", "game": "Archivo", "album_id": "55"}])
        backend._ingest_telegram_items([{"id": 40, "name": "otro.zip", "game": "Otro"}])
        backend._ingest_telegram_items([{"id": 32, "name": "archive.part2.rar", "game": "Juego",
                                         "album_id": "55", "caption_title": "Juego"}], True)
        self.assertEqual(backend.game_items_snapshot("Archivo")["total"], 0)
        self.assertEqual([i["id"] for i in backend.game_items_snapshot("Juego")["items"]], [31, 32])
        self.assertEqual(backend.game_summaries["Juego"]["file_count"], 2)
        self.assertEqual(backend.game_items_snapshot("Otro")["total"], 1)

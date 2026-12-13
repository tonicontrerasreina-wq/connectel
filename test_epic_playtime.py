"""Offline Epic playtime regression tests; never use a real account/token."""
import importlib.util
import tempfile
import unittest
from pathlib import Path
from urllib.error import HTTPError

spec = importlib.util.spec_from_file_location("connectel_epic_playtime_source", Path(__file__).with_name("telegram_downloader.py"))
source = importlib.util.module_from_spec(spec)
spec.loader.exec_module(source)


class EpicPlaytimeTests(unittest.TestCase):
    def test_artifact_mapping_cache_and_transient_errors(self):
        with tempfile.TemporaryDirectory() as td:
            cache = Path(td) / "epic-playtime.json"
            calls = []
            def fetch(url, **kwargs):
                calls.append(url)
                return [{"artifactId": "Fortnite", "totalTime": 3660},
                        {"artifactId": "Unplayed", "totalTime": 0}]
            totals = source.epic_playtime_seconds("fake", "account-a", cache_path=cache, fetch=fetch, now=1000)
            self.assertEqual(source.epic_game_playtime_minutes(totals, "FORTNITE"), 61)
            self.assertEqual(source.epic_game_playtime_minutes(totals, "Unplayed"), 0)
            self.assertIsNone(source.epic_game_playtime_minutes(totals, "Unknown"))
            source.epic_playtime_seconds("fake", "account-a", cache_path=cache, fetch=fetch, now=1100)
            self.assertEqual(len(calls), 1)
            def denied(url, **kwargs):
                raise HTTPError(url, 401, "expired", {}, None)
            retained = source.epic_playtime_seconds("fake", "account-a", cache_path=cache, fetch=denied, now=2000)
            self.assertEqual(retained["fortnite"], 3660)
            self.assertEqual(source.epic_playtime_seconds("", "account-b", cache_path=cache, now=2000), {})

    def test_new_sync_never_decreases_verified_total(self):
        with tempfile.TemporaryDirectory() as td:
            cache = Path(td) / "epic-playtime.json"
            source.epic_playtime_seconds("fake", "a", cache_path=cache,
                fetch=lambda *_args, **_kw: [{"artifactId": "game", "totalTime": 4000}], now=1000)
            totals = source.epic_playtime_seconds("fake", "a", cache_path=cache,
                fetch=lambda *_args, **_kw: [{"artifactId": "game", "totalTime": 2000}], now=2000)
            self.assertEqual(totals["game"], 4000)


if __name__ == "__main__":
    unittest.main()

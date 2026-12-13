"""Ubisoft v4.27 offline regressions: synthetic caches, never reads real accounts."""
import importlib.util
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

# The other regression module provides a harmless Telethon substitute for import.
import test_telegram_v4_27
app = test_telegram_v4_27.app


def game(i, name):
    return {"install_id": i, "launch_id": i+100, "name": name}


class UbisoftV427Tests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.base = Path(self.temp.name)
        self.local_cache = self.base / 'Local' / 'Ubisoft Game Launcher' / 'cache'
        self.install_cache = self.base / 'Programs' / 'Ubisoft' / 'Ubisoft Game Launcher' / 'cache'
        self.local_cache.mkdir(parents=True)
        self.install_cache.mkdir(parents=True)
        self.env = patch.dict(os.environ, {
            'LOCALAPPDATA': str(self.base / 'Local'),
            'ProgramFiles(x86)': str(self.base / 'Programs'),
            'ProgramFiles': str(self.base / 'NoPrograms'),
            'ProgramW6432': str(self.base / 'NoPrograms2'),
        })
        self.env.start()
        self.addCleanup(self.env.stop)
        self.winreg = patch.object(app, 'winreg', None)
        self.winreg.start()
        self.addCleanup(self.winreg.stop)

    def test_web_only_first_cache_does_not_mask_real_library(self):
        (self.local_cache / 'http2').mkdir()
        cfg = self.install_cache / 'configuration' / 'configurations'
        cfg.parent.mkdir()
        cfg.write_bytes(b'config')
        folder = self.install_cache / 'ownership'
        folder.mkdir()
        (folder / 'active').write_bytes(b'owned')
        caches = app.find_ubisoft_caches()
        self.assertEqual(len(caches), 2)
        self.assertEqual(app.find_ubisoft_cache(), self.install_cache)
        with (patch.object(app, 'parse_ubisoft_configs', return_value=[game(101, "Assassin's Creed Odyssey")]),
              patch.object(app, 'parse_ubisoft_ownership', return_value={101, 201}),
              patch.object(app, 'ubisoft_installed_games', return_value={})):
            found, msg = app.scan_ubisoft_library()
        self.assertEqual(len(found), 1, msg)
        self.assertEqual(found[0]['name'], "Assassin's Creed Odyssey")
        self.assertEqual(found[0]['source'], 'ubisoft')
        self.assertFalse(found[0]['installed'])

    def test_separate_configuration_and_ownership_are_matched(self):
        cfg = self.local_cache / 'configuration' / 'configurations'
        cfg.parent.mkdir()
        cfg.write_bytes(b'config')
        own = self.install_cache / 'ownership'
        own.mkdir()
        (own / 'active').write_bytes(b'owned')
        with (patch.object(app, 'parse_ubisoft_configs', return_value=[game(101, 'Legitimate Game'), game(202, 'Not Owned')]),
              patch.object(app, 'parse_ubisoft_ownership', return_value={101, 201}),
              patch.object(app, 'ubisoft_installed_games', return_value={})):
            games, status = app.scan_ubisoft_library()
        self.assertEqual([g['name'] for g in games], ['Legitimate Game'], status)

    def test_most_recent_account_is_selected_and_not_unioned(self):
        cfg = self.local_cache / 'configuration' / 'configurations'
        cfg.parent.mkdir()
        cfg.write_bytes(b'config')
        own = self.install_cache / 'ownership'
        own.mkdir()
        old = own / 'old-account'
        active = own / 'active-account'
        old.write_bytes(b'old')
        active.write_bytes(b'active')
        os.utime(old, (100, 100))
        os.utime(active, (200, 200))
        def parse_owned(p):
            return {101, 201} if p == active else {202, 302}
        with (patch.object(app, 'parse_ubisoft_configs', return_value=[game(101, 'Mine'), game(202, 'Another Account')]),
              patch.object(app, 'parse_ubisoft_ownership', side_effect=parse_owned),
              patch.object(app, 'ubisoft_installed_games', return_value={})):
            games, _ = app.scan_ubisoft_library()
        self.assertEqual([g['name'] for g in games], ['Mine'])

    def test_watching_both_caches_detects_updates(self):
        (self.local_cache / 'http2').mkdir()
        cfg = self.install_cache / 'configuration' / 'configurations'
        cfg.parent.mkdir()
        cfg.write_bytes(b'v1')
        first = app.ubisoft_local_signature()
        cfg.write_bytes(b'v2-more-bytes')
        second = app.ubisoft_local_signature()
        self.assertNotEqual(first, second)

    def test_empty_without_account_proof_never_invents_titles(self):
        cfg = self.install_cache / 'configuration' / 'configurations'
        cfg.parent.mkdir()
        cfg.write_bytes(b'config')
        with (patch.object(app, 'parse_ubisoft_configs', return_value=[game(202, 'Not Owned')]),
              patch.object(app, 'ubisoft_installed_games', return_value={})):
            games, msg = app.scan_ubisoft_library()
        self.assertEqual(games, [])
        self.assertIn('licencias', msg)


if __name__ == '__main__':
    unittest.main(verbosity=2)

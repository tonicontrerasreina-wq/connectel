"""v4.28 Ubisoft: synthetic binary fixtures, ownership and diagnostics.
No private Ubisoft files, accounts, or network are accessed.
"""
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
import test_telegram_v4_27
app = test_telegram_v4_27.app


def vi(n):
    result = bytearray()
    while True:
        q, r = divmod(n, 128)
        result.append(r | (128 if q else 0))
        if not q:
            return bytes(result)
        n = q


def configuration_record(iid, lid, name):
    text = ("root:\n  name: " + name + "\n  start_game:\n"
            + "    online:\n      executable: example.exe\n"
            + "  version: 1\n" * 50).encode()
    for size in range(len(text), len(text) + 50):
        blob = bytes((10,)) + vi(size) + b'\x08' + vi(iid) + b'\x10' + vi(lid) + b'\x1a' + text
        # Match the actual launcher record size semantics rather than hard-coding offsets.
        _, _, _, header = app._ubi_config_header(blob)
        if app._ubi_config_header(blob)[0] + header == len(blob):
            return blob
    raise AssertionError('Failed to synthesize Ubisoft config record')


class Ubi428(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.cache = self.root / 'Local' / 'Ubisoft Game Launcher' / 'cache'
        self.cache.mkdir(parents=True)
        self.p = patch.dict(os.environ, {
            'LOCALAPPDATA': str(self.root / 'Local'),
            'ProgramFiles(x86)': str(self.root / 'Unused1'),
            'ProgramFiles': str(self.root / 'Unused2'),
            'ProgramW6432': str(self.root / 'Unused3'),
        })
        self.p.start()
        self.addCleanup(self.p.stop)
        self.reg = patch.object(app, 'winreg', None)
        self.reg.start()
        self.addCleanup(self.reg.stop)
        self.out = patch.object(app, 'APP_DIR', self.root)
        self.out.start()
        self.addCleanup(self.out.stop)

    def test_two_binary_records_parsed_with_correct_apostrophes(self):
        p = self.cache / 'configuration' / 'configurations'
        p.parent.mkdir()
        p.write_bytes(configuration_record(101, 201, "Assassin's Creed Odyssey") +
                      configuration_record(102, 202, 'Another New Game'))
        actual = app.parse_ubisoft_configs(p)
        self.assertEqual(len(actual), 2, actual)
        self.assertEqual(actual[0]['name'], "Assassin's Creed Odyssey")
        self.assertEqual(actual[1]['name'], 'Another New Game')

    def test_registry_fallback_not_manual_titles(self):
        game_dir = self.root / 'installed'
        game_dir.mkdir()
        (game_dir / 'game.exe').touch()
        with (patch.object(app, 'ubisoft_installed_games', return_value={101: str(game_dir)}),
              patch.object(app, 'ubisoft_installed_registry_titles', return_value={101: ('Some New Title', str(game_dir))})):
            found, msg = app.scan_ubisoft_library()
        self.assertEqual([f['name'] for f in found], ['Some New Title'])
        self.assertTrue(found[0]['installed'])

    def test_partial_install_is_kept_but_is_not_playable(self):
        game_dir = self.root / 'downloading'
        game_dir.mkdir()
        (game_dir / 'uplay_install.state').touch()
        staging = game_dir / 'uplay_download' / '101'
        staging.mkdir(parents=True)
        (staging / 'game.exe').touch()
        with (patch.object(app, 'ubisoft_installed_games', return_value={101: str(game_dir)}),
              patch.object(app, 'ubisoft_installed_registry_titles', return_value={101: ('Some New Title', str(game_dir))})):
            found, _ = app.scan_ubisoft_library()
            self.assertEqual(len(found), 1)
            self.assertFalse(found[0]['installed'])
            self.assertTrue(found[0]['installing'])
            self.assertFalse(app.provider_installed_state('ubisoft', '101'))
            (game_dir / 'game.exe').touch()
            self.assertTrue(app.provider_installed_state('ubisoft', '101'))

    def test_unowned_configuration_not_mistaken_for_bought_game(self):
        p = self.cache / 'configuration' / 'configurations'
        p.parent.mkdir()
        p.write_bytes(configuration_record(101, 201, 'Not My Game'))
        with (patch.object(app, 'ubisoft_installed_games', return_value={}),
              patch.object(app, 'ubisoft_installed_registry_titles', return_value={})):
            found, msg = app.scan_ubisoft_library()
        self.assertEqual(found, [])
        self.assertIn('licencias', msg)

    def test_diagnostic_is_safe_and_explains_which_stage_failed(self):
        p = self.cache / 'configuration' / 'configurations'
        p.parent.mkdir()
        p.write_bytes(configuration_record(101, 201, 'Do Not Share Game Name'))
        with (patch.object(app, 'ubisoft_installed_games', return_value={}),
              patch.object(app, 'ubisoft_installed_registry_titles', return_value={})):
            app.scan_ubisoft_library()
        result = (self.root / 'ubisoft_diagnostico.txt').read_text(encoding='utf-8')
        self.assertIn('configuration_records: 1', result)
        self.assertIn('ownership_records: 0', result)
        self.assertIn('sin licencias', result)
        self.assertNotIn('Do Not Share', result)
        self.assertNotIn(str(self.root), result)
        self.assertNotIn('101', result)


if __name__ == '__main__':
    unittest.main(verbosity=2)

"""Offline regression tests for Epic's current installation database."""
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from test_ea_and_download_v429 import app


class EpicModernInstallationsTest(unittest.TestCase):
    def test_latest_revision_controls_install_state_and_legacy_is_retained(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            ledger = root / 'installations.jsonl'
            game = root / 'game'
            game.mkdir()
            legacy = root / 'Epic' / 'EpicGamesLauncher' / 'Data' / 'Manifests'
            legacy.mkdir(parents=True)
            (legacy / 'old.item').write_text(json.dumps({
                'AppName': 'old', 'CatalogNamespace': 'old-ns',
                'CatalogItemId': 'old-id', 'InstallLocation': str(game)}))
            base = {'namespace': 'ns', 'itemId': 'id', 'artifactId': 'app',
                    'dir': str(game), 'platform': 'Windows'}
            ledger.write_text('\n'.join(json.dumps(row) for row in [
                {'version': 1, 'entries': 3},
                {**base, 'complete': True},
                {**base, 'complete': False},
                {**base, 'complete': True, 'platform': 'Mac'},
            ]), encoding='utf-8')
            with patch.dict(app.os.environ, {'PROGRAMDATA': tmp}), \
                    patch.object(app, 'epic_installation_ledgers', return_value=(ledger,)):
                self.assertNotIn(('ns', 'id'), app.epic_installed_games())
                self.assertTrue(app.epic_installed_games(include_incomplete=True)[('ns', 'id')]['installing'])
                self.assertIn(('old-ns', 'old-id'), app.epic_installed_games())
                before = app.epic_local_signature()
                with ledger.open('a', encoding='utf-8') as stream:
                    stream.write('\n' + json.dumps({**base, 'complete': True}))
                self.assertIn(('ns', 'id'), app.epic_installed_games())
                self.assertNotEqual(before, app.epic_local_signature())


if __name__ == '__main__':
    unittest.main()

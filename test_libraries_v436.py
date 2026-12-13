import unittest
from pathlib import Path
from unittest.mock import patch

from test_telegram_v4_27 import app


def int_field(number, value):
    return bytes([number << 3, value])


def bytes_field(number, data):
    return bytes([(number << 3) | 2, len(data)]) + data


class LibraryTests(unittest.TestCase):
    def test_modern_ubisoft_catalog_reports_playable_base_games(self):
        def row(id_, yaml):
            return bytes_field(1, int_field(1, id_) + int_field(2, id_) + bytes_field(3, yaml))

        catalog = (
            row(11, b"root:\n  name: Base Game\n  start_game:\n")
            + row(12, b"root:\n  name: Bonus Pack\n  is_ulc: yes\n  start_game:\n")
            + row(13, b"root:\n  name: Game (Other Store)\n  third_party_platform:\n  start_game:\n")
        )
        with patch.object(app, "_ubi_vdat_library_bytes", return_value=catalog):
            self.assertEqual(app.parse_ubisoft_configs(Path("configurations.vdat")), [
                {"name": "Base Game", "launch_id": 11, "install_id": 11},
            ])

    def test_modern_ubisoft_ownership_uses_product_ids(self):
        owned = bytes_field(1, int_field(1, 11) + int_field(2, 12) + bytes_field(4, b"metadata"))
        with patch.object(app, "_ubi_vdat_library_bytes", return_value=owned):
            self.assertEqual(app.parse_ubisoft_ownership(Path("profile.vdat")), {11, 12})

    def test_ea_visible_library_preserves_install_evidence(self):
        installed = {"name": "Example Game", "installed": True, "install_path": "C:/Games/Example"}
        rows = app._ea_merge_visible_games([installed], ["Example™ Game", "Another Game", "Another Game"])
        self.assertEqual([game["name"] for game in rows], ["Another Game", "Example Game"])
        self.assertFalse(rows[0]["installed"])
        self.assertIs(rows[1], installed)

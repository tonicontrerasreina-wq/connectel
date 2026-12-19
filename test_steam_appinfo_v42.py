"""Steam's sharded v42 cache must keep working after the old file disappears."""
import struct
import tempfile
import unittest
from pathlib import Path

import telegram_downloader as app


def shard_for(appid):
    value = appid & 0xFFFFFFFF
    value ^= value >> 16
    value = value * 0x85EBCA6B & 0xFFFFFFFF
    value ^= value >> 13
    value = value * 0xC2B2AE35 & 0xFFFFFFFF
    value ^= value >> 16
    return value & 0xFF


def write_shard(directory, appid, kind, name):
    shard = shard_for(appid)
    keys = ("appinfo", "common", "name", "type")
    field = lambda typ, index: bytes((typ,)) + struct.pack("<I", index)
    payload = (field(0, 0) + field(0, 1) + field(1, 2) + name.encode() + b"\0" +
               field(1, 3) + kind.encode() + b"\0" + b"\x08\x08\x08")
    header = struct.pack("<IIIIIII", 0x0756442A, 1, shard, 256, 1, 16, len(keys)) + bytes(16)
    manifest = struct.pack("<IIII", appid, 0, len(payload) + 20, 0)
    strings = b"".join(key.encode() + b"\0" for key in keys)
    (directory / f"appinfo_{shard:02x}.vdf").write_bytes(
        header + manifest + strings + bytes(20) + payload)


class SteamAppInfoV42Tests(unittest.TestCase):
    def test_sharded_cache_confirms_games_and_rejects_software(self):
        with tempfile.TemporaryDirectory() as td:
            path = Path(td)
            write_shard(path, 480, "game", "Spacewar")
            write_shard(path, 100, "application", "Software")
            found, classified = app.parse_steam_appinfo(path, {480, 100})
            self.assertEqual(found, {480: "Spacewar"})
            self.assertEqual(classified, {480, 100})

    def test_find_steam_directory_with_only_shards(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / "Steam"
            cache = root / "appcache" / "appinfo"
            cache.mkdir(parents=True)
            write_shard(cache, 480, "game", "Spacewar")
            from unittest.mock import patch
            with patch.object(app, "winreg", None), patch.dict("os.environ", {"ProgramFiles(x86)": td, "ProgramFiles": td}):
                self.assertEqual(app.find_steam_dir(), root)

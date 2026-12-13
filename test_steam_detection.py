"""Offline regression tests; no real Steam account or internet needed."""
import ast
from pathlib import Path
import logging
import json
import os
import time
import re
import struct
import tempfile
import sys
from urllib.parse import urlencode

SOURCE = Path(__file__).with_name('telegram_downloader.py').read_text(encoding='utf8')
NAMES = {
    '_read_cstring', '_read_wstring', '_parse_binary_vdf', '_parse_binary_vdf_inline',
    'parse_steam_appinfo', 'steam_only_library_games', '_steam_library_game_allowed',
    'steam_library_appids', 'steam_local_library', 'scan_steam_library',
    'steam_new_library_appids',
    'steam_account_last_played', 'steam_account_playtime_minutes',
    'steam_hidden_appids', 'steam_save_current_snapshot',
    'steam_load_current_snapshot', 'steam_load_snapshot_removed',
    'steam_local_missing_demos', '_vdf_named_block',
}
tree = ast.parse(SOURCE)
fns = [n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name in NAMES]
scope = {
    'Path': Path, 'struct': struct, 're': re, 'json': json, 'os': os, 'time': time,
    'STEAM_NON_LIBRARY_GAME_APPIDS': {480},
    'log': lambda msg: logging.warning(msg),
    'urlencode': urlencode, 'sys': sys,
}
exec(compile(ast.Module(body=fns, type_ignores=[]), '<steam-scanner>', 'exec'), scope)
real_new_library_appids = scope['steam_new_library_appids']
scope['steam_new_library_appids'] = lambda directory: set()
real_hidden = scope['steam_hidden_appids']


def test_last_played_active_account():
    with tempfile.TemporaryDirectory() as td:
        root = Path(td)
        active = root / 'userdata' / '123' / 'config'
        other = root / 'userdata' / '456' / 'config'
        active.mkdir(parents=True)
        other.mkdir(parents=True)
        active.joinpath('localconfig.vdf').write_text('"apps" {\n "100" { "LastPlayed" "1700000000" "Playtime" "172" }\n "200" { "LastPlayed" "0" "Playtime" "0" }\n}')
        other.joinpath('localconfig.vdf').write_text('"apps" {\n "999" { "LastPlayed" "1800000000" "Playtime" "999" }\n}')
        assert scope['steam_account_last_played'](root, '123') == {100: 1700000000}
        assert scope['steam_account_playtime_minutes'](root, '123') == {100: 172, 200: 0}


test_last_played_active_account()


def kvobj(key, data):
    return b'\x00' + key.encode() + b'\x00' + data + b'\x08'


def kvstr(key, value):
    return b'\x01' + key.encode() + b'\x00' + value.encode() + b'\x00'


def entry(appid, name, kind):
    vdf = kvobj('appinfo', kvobj('common', kvstr('name', name) + kvstr('type', kind)))
    vdf += b'\x07some_value\x00' + struct.pack('<Q', 12345) + b'\x08'
    return struct.pack('<II', appid, 60 + len(vdf)) + bytes(60) + vdf

with tempfile.TemporaryDirectory() as td:
    root = Path(td)
    global_cache = root / 'appcache' / 'librarycache'
    global_cache.mkdir(parents=True)
    apps = [
        (100, 'My Game', 'game'),
        (200, 'My Demo', 'demo'),
        (300, 'Steam Hardware', 'hardware'),
        (400, 'Unsupported Software', 'application'),
        (500, 'Tool', 'tool'),
        (600, 'Expansion DLC', 'dlc'),
        (700, 'Installed Game', 'game'),
        (800, 'New Demo', 'demo'),
        (850, 'Installed Demo', 'demo'),
        (860, 'Installed Playtest', 'beta'),
        (900, 'Owned Game', 'game'),
        (950, 'Family Game', 'game'),
        (480, 'Spacewar', 'game'),
        (999, 'Portal (not owned)', 'game'),
        (570, 'Dota 2 (not owned)', 'game'),
    ]
    path = root / 'appcache' / 'appinfo.vdf'
    path.write_bytes(struct.pack('<II', 0x07564428, 1) + b''.join(entry(*row) for row in apps) + b'\x00\x00\x00\x00')
    # Global artwork exists for ALL apps, including those that the user does NOT own.
    for i, name, kind in apps:
        (global_cache / f'{i}_library_600x900.jpg').write_bytes(b'art')

    # Active account only has activity/metadata for these app IDs.
    active_apps = {100, 200, 700, 800, 300}
    active_user_cache = {100, 200, 800, 999, 300}
    active_license_ids = {100, 700, 900, 300}
    scope['steam_account_appids'] = lambda directory, sid: active_apps
    scope['steam_user_cache_appids'] = lambda directory, sid: active_user_cache
    scope['steam_local_owned_appids'] = lambda directory, sid: active_license_ids
    scope['steam_store_app_names'] = lambda ids, allowed_types=None: (_ for _ in ()).throw(AssertionError('Unexpected Store request'))
    scope['find_steam_dir'] = lambda: root
    scope['steam_current_steamid64'] = lambda directory: '76561198000000000'
    scope['steam_installed_games'] = lambda directory: {700: {'name': 'Installed Game', 'path': 'C:/Steam/700'}, 999: {'name': 'Portal (not owned)', 'path': 'C:/Steam/999'}}
    scope['steam_profile_library'] = lambda expected_steamid: ({100: 'My Game', 200: 'My Demo', 700: 'Installed Game', 800: 'New Demo', 900: 'Owned Game', 400: 'Unsupported Software', 480: 'Spacewar'}, 'public profile')
    scope['steam_hidden_appids'] = lambda directory, sid: set()
    scope['STEAM_LIBRARY_SNAPSHOT_PATH'] = root / 'snapshot.json'

    local, msg = scope['steam_local_library'](root, scope['steam_installed_games'](root), '76561198000000000')
    assert set(local) == {100, 200, 700, 800, 900}, local
    assert 900 not in active_apps and 900 not in scope['steam_installed_games'](root)
    scanned, status = scope['scan_steam_library']()
    assert {int(row['source_id']) for row in scanned} == {100, 200, 700, 800, 900}, scanned
    assert not any(i in {999, 570, 400, 300, 500, 600, 480} for i in {int(g['source_id']) for g in scanned})
    assert any(row['installed'] for row in scanned if int(row['source_id']) == 700)
    print('PASS: shared artwork does NOT imply membership in current account')
    print('PASS: account games/demos retained; hardware/software/tools/DLC filtered')
    print('PASS: account-local demo cache can supplement incomplete public profile')

    # Numbered image-cache directories can survive account switches, removed
    # licenses and Store visits. They must not add games to the active account.
    assert scope['steam_library_appids'](root) == set()
    (global_cache / '950').mkdir()
    family, _ = scope['scan_steam_library']()
    assert 950 not in {int(row['source_id']) for row in family}
    assert 999 not in {int(row['source_id']) for row in family}
    (global_cache / '950').rmdir()
    print('PASS: numbered Steam artwork cache does not confer ownership')

    # New artwork directories from the current Steam session can supply games
    # that have not yet acquired account app nodes. Old folders remain ignored.
    (global_cache / '950').mkdir()
    scope['steam_new_library_appids'] = lambda directory: {950, 480}
    live, _ = scope['scan_steam_library']()
    assert 950 in {int(row['source_id']) for row in live}
    assert 999 not in {int(row['source_id']) for row in live}
    assert 480 not in {int(row['source_id']) for row in live}
    scope['steam_new_library_appids'] = lambda directory: set()
    (global_cache / '950').rmdir()
    print('PASS: newly created Steam cache game is added; Spacewar stays excluded')

    (root / 'config').mkdir()
    login = root / 'config' / 'loginusers.vdf'
    login.write_text('account', encoding='utf-8')
    os.utime(login, (time.time() - 120, time.time() - 120))
    (global_cache / '950').mkdir()
    assert 950 in real_new_library_appids(root)
    os.utime(login, (time.time() + 120, time.time() + 120))
    assert 950 not in real_new_library_appids(root)
    (global_cache / '950').rmdir()
    print('PASS: cache creation is compared with the current Steam login')

    # Even installed demos may belong to another account on a shared PC.
    original_installed = scope['steam_installed_games']
    scope['steam_installed_games'] = lambda directory: {
        **original_installed(directory),
        850: {'name': 'Installed Demo', 'path': 'C:/Steam/850'},
        860: {'name': 'Installed Playtest', 'path': 'C:/Steam/860'},
    }
    with_installed_demo, _ = scope['scan_steam_library']()
    assert 850 not in {int(g['source_id']) for g in with_installed_demo}
    assert 860 not in {int(g['source_id']) for g in with_installed_demo}
    assert 999 not in {int(g['source_id']) for g in with_installed_demo}
    scope['steam_installed_games'] = original_installed
    print('PASS: machine-wide install manifests cannot add another account’s demos or games')

    # A previous release saved cache-derived games in snapshots. Invalidate
    # that unverified format even when the account number matches.
    scope['STEAM_LIBRARY_SNAPSHOT_PATH'].write_text(json.dumps({
        'account': '76561198000000000', 'games': {'950': 'Family Game', '999': 'Portal (not owned)'}
    }), encoding='utf-8')
    assert scope['steam_load_current_snapshot']('76561198000000000') == {}
    print('PASS: snapshots from the cache-based release are invalidated')
    scope['scan_steam_library']()  # establish a fresh, verified account snapshot

    # A removed full game MUST NOT be resurrected by licenses, installed
    # manifests, personal app nodes or a once-seen per-user library cache.
    scope['steam_profile_library'] = lambda sid: ({200: 'My Demo', 700: 'Installed Game', 800: 'New Demo', 900: 'Owned Game'}, 'updated public profile')
    dropped, _ = scope['scan_steam_library']()
    assert {int(g['source_id']) for g in dropped} == {200, 700, 800, 900}, dropped
    print('PASS: removed games disappear on online sync even if local license/cache remains')

    # Disconnect afterwards; the last authoritative snapshot must prevent the
    # same stale game from returning while offline.
    scope['steam_profile_library'] = lambda sid: ({}, 'private')
    offline, _ = scope['scan_steam_library']()
    assert {int(g['source_id']) for g in offline} == {200, 700, 800, 900}, offline
    print('PASS: removed game stays absent during offline fallback')

    # A newly acquired account game can arrive in localconfig after the last
    # successful public response. It must appear without reviving removed IDs.
    active_apps.add(950)
    active_license_ids.add(950)
    added, _ = scope['scan_steam_library']()
    assert {int(g['source_id']) for g in added} == {200, 700, 800, 900, 950}, added
    active_apps.remove(950)
    active_license_ids.remove(950)
    print('PASS: new account game is merged with the offline snapshot')

    # Hidden local Steam Library games must disappear regardless of licenses.
    scope['steam_hidden_appids'] = lambda directory, sid: {700}
    hidden, _ = scope['scan_steam_library']()
    assert 700 not in {int(g['source_id']) for g in hidden}
    scope['steam_hidden_appids'] = lambda directory, sid: set()
    print('PASS: Hidden=1 removes game from normal Library display')

    # Ensure the actual VDF hidden-state reader handles independent app nodes.
    acct = int('76561198000000000') & 0xFFFFFFFF
    config = root / 'userdata' / str(acct) / 'config' / 'localconfig.vdf'
    config.parent.mkdir(parents=True, exist_ok=True)
    config.write_text('''"UserLocalConfigStore"\n{\n"Software" { "Valve" { "Steam" { "apps"\n{\n"700" { "Hidden" "1" }\n"200" { "Hidden" "0" }\n} } } } }''')
    assert real_hidden(root, '76561198000000000') == {700}
    print('PASS: per-user Hidden flag decoded without hiding unrelated games')

    # An account switch must stop drawing from the other user's cache.
    scope['steam_account_appids'] = lambda directory, sid: {900}
    scope['steam_user_cache_appids'] = lambda directory, sid: set()
    scope['steam_local_owned_appids'] = lambda directory, sid: {900}
    second, msg = scope['steam_local_library'](root, {}, '76561198000000001')
    assert set(second) == {900}, second
    print('PASS: account switch uses active-user signals')

    # Missing all account-specific data must not make Portal/Dota/etc. appear.
    scope['steam_account_appids'] = lambda directory, sid: set()
    scope['steam_user_cache_appids'] = lambda directory, sid: set()
    scope['steam_local_owned_appids'] = lambda directory, sid: set()
    scope['STEAM_LIBRARY_SNAPSHOT_PATH'] = root / 'empty-snapshot.json'
    scope['steam_profile_library'] = lambda sid: ({}, 'private')
    scanned, status = scope['scan_steam_library']()
    assert not scanned, scanned
    print('PASS: missing ownership sources never use common artwork as fallback')

    # When a new demo is added, no new whitelist entry is required.
    scope['steam_account_appids'] = lambda directory, sid: {200, 800}
    scope['steam_user_cache_appids'] = lambda directory, sid: {200, 800}
    scope['steam_local_owned_appids'] = lambda directory, sid: set()
    scanned, status = scope['scan_steam_library']()
    assert {int(row['source_id']) for row in scanned} == {200, 800}, scanned
    print('PASS: demos discovered automatically (no name/AppID whitelist)')

    # A new demo may reach this account's Library cache before localconfig gets
    # an app node. The public games feed and an older snapshot can both omit it.
    # Shared artwork or ordinary cached games must still not confer ownership.
    scope['steam_account_appids'] = lambda directory, sid: set()
    scope['steam_local_owned_appids'] = lambda directory, sid: set()
    scope['steam_user_cache_appids'] = lambda directory, sid: {200, 300, 999}
    scope['STEAM_LIBRARY_SNAPSHOT_PATH'] = root / 'demo-snapshot.json'
    scope['steam_profile_library'] = lambda sid: ({900: 'Owned Game'}, 'public profile')
    scanned, status = scope['scan_steam_library']()
    assert {int(row['source_id']) for row in scanned} == {200, 900}, scanned
    scope['steam_profile_library'] = lambda sid: ({}, 'network unavailable')
    scanned, status = scope['scan_steam_library']()
    assert {int(row['source_id']) for row in scanned} == {200, 900}, scanned
    scope['steam_hidden_appids'] = lambda directory, sid: {200}
    scanned, status = scope['scan_steam_library']()
    assert {int(row['source_id']) for row in scanned} == {900}, scanned
    print('PASS: account-cached demos survive public-feed omissions and offline snapshots')

# Modern binary Steam appinfo v41 with a string table
with tempfile.TemporaryDirectory() as td:
    strings = ['appinfo', 'common', 'name', 'type', 'tstamp']
    def rec(k): return struct.pack('<I', strings.index(k))
    def entry41(appid, name, kind):
        raw = (b'\x00' + rec('appinfo') + b'\x00' + rec('common')
               + b'\x01' + rec('name') + name.encode() + b'\x00'
               + b'\x01' + rec('type') + kind.encode() + b'\x00'
               + b'\x07' + rec('tstamp') + struct.pack('<Q', 1)
               + b'\x08\x08\x08')
        return struct.pack('<II', appid, len(raw) + 60) + bytes(60) + raw
    records = entry41(111, 'Game', 'game') + entry41(222, 'Demo', 'demo') + entry41(333, 'Hardware', 'hardware')
    offset = 16 + len(records) + 4
    data = (struct.pack('<IIQ', 0x07564429, 1, offset) + records + b'\x00'*4 +
            struct.pack('<I', len(strings)) + b''.join(x.encode() + b'\x00' for x in strings))
    file = Path(td) / 'appinfo.vdf'
    file.write_bytes(data)
    found, typed = scope['parse_steam_appinfo'](file, {111, 222, 333})
    assert set(found) == {111, 222} and typed == {111, 222, 333}, (found, typed)
    print('PASS: modern v41 metadata parsing')

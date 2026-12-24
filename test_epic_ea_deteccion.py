import os, tempfile, unittest, urllib.error
from pathlib import Path
from unittest import mock

import telegram_downloader as app


def http_error(code):
    return urllib.error.HTTPError("https://x", code, "x", {}, None)


class EpicNetwork(unittest.TestCase):
    def setUp(self):
        app.epic_forget_access_token()
        self.session = {"refresh_token": "r1", "account_id": "a"}
        for name, value in (("load_epic_session", lambda: dict(self.session)),
                            ("save_epic_session", lambda obj: self.session.update(obj)), ("log", lambda *_: None)):
            patch = mock.patch.object(app, name, value); patch.start(); self.addCleanup(patch.stop)
        self.addCleanup(app.epic_forget_access_token)

    def test_access_token_is_reused_until_it_expires(self):
        with mock.patch.object(app, "epic_request_token", return_value={"access_token": "t", "refresh_token": "r2", "expires_in": 7200}) as call:
            self.assertEqual([app.epic_login_with_refresh() for _ in range(3)], ["t"] * 3)
            self.assertEqual(call.call_count, 1)
            app.epic_forget_access_token(); app.epic_login_with_refresh()
            self.assertEqual(call.call_count, 2)

    def test_dropped_connection_is_retried_but_bad_login_is_not(self):
        naps = []
        call = mock.Mock(side_effect=[urllib.error.URLError(ConnectionResetError()), TimeoutError(), "ok"])
        self.assertEqual(app.epic_retry(call, sleep=naps.append), "ok")
        self.assertEqual(len(naps), 2)
        call = mock.Mock(side_effect=http_error(400))
        with self.assertRaises(urllib.error.HTTPError):
            app.epic_retry(call, sleep=naps.append)
        self.assertEqual(call.call_count, 1)

    def scan(self, exc):
        cached = {"epic": [{"name": "Juego", "source": "epic", "source_id": "ns:cid", "launcher_id": "ns:cid:App", "installed": False}]}
        local = {"namespace": "ns", "catalog_id": "cid", "app_name": "App", "path": "C:/x", "installing": False}
        with mock.patch.object(app, "epic_login_with_refresh", side_effect=exc), \
             mock.patch.object(app, "load_provider_cache", return_value=cached), \
             mock.patch.object(app, "epic_installed_games", return_value={("ns", "cid"): local, ("app", "App"): local}):
            return app.scan_epic_library()

    def test_offline_keeps_library_and_updates_install_state(self):
        games, message = self.scan(urllib.error.URLError("reset"))
        self.assertEqual([(g["name"], g["installed"]) for g in games], [("Juego", True)])
        self.assertIn("Sin conexión", message)
        self.assertIn("caducado", self.scan(app.EpicSessionExpired("x"))[1])

    def test_failed_catalog_request_does_not_remove_an_owned_game(self):
        previous = {"epic": [{"source_id": "ns:cid", "metadata": {"cover": "https://c"}}]}
        with tempfile.TemporaryDirectory() as folder, \
             mock.patch.object(app, "EPIC_TITLE_CACHE_PATH", Path(folder) / "t.json"), \
             mock.patch.object(app, "epic_login_with_refresh", return_value="t"), \
             mock.patch.object(app, "epic_playtime_seconds", return_value={}), \
             mock.patch.object(app, "epic_library_records", return_value=[
                 {"namespace": "ns", "catalogItemId": "cid", "appName": "App", "sandboxName": "Juego"},
                 {"namespace": "zz", "catalogItemId": "nuevo", "appName": "B", "sandboxName": "Desconocido"}]), \
             mock.patch.object(app, "http_json", return_value=[]), \
             mock.patch.object(app, "epic_catalog_item", return_value=None), \
             mock.patch.object(app, "epic_installed_games", return_value={}), \
             mock.patch.object(app, "load_provider_cache", return_value=previous):
            games, _ = app.scan_epic_library()
        self.assertEqual([g["name"] for g in games], ["Juego"])
        self.assertEqual(games[0]["metadata"], {"cover": "https://c"})


class EpicFolders(unittest.TestCase):
    def test_folders_are_matched_with_the_known_library(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            for name in ("rocketleague", "OtraRuta", "Desconocido"):
                (root / name / ".egstore").mkdir(parents=True); (root / name / ".egstore" / "A.manifest").write_bytes(b"")
            (root / "medio" / ".egstore" / "Pending").mkdir(parents=True)
            (root / "medio" / ".egstore" / "A.manifest").write_bytes(b"")
            (root / "luto").mkdir()
            library = [{"name": n, "launcher_id": f"ns:{i}:{app_id}", "install_path": path} for i, (n, app_id, path) in enumerate((
                ("Rocket League®", "Sugar", ""), ("Fortnite", "Fortnite", str(root / "OtraRuta")),
                ("Medio", "Half", ""), ("Luto", "L", "")))]
            found = app._epic_folder_games([root, root / "no"], library)
            self.assertEqual({k[1] for k in found if k[0] == "app"}, {"Sugar", "Fortnite"})


class EaInstallData(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(); self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        patch = mock.patch.dict(os.environ, {"PROGRAMDATA": str(self.root)}); patch.start(); self.addCleanup(patch.stop)
        base = self.root / "EA Desktop" / "InstallData" / "EA SPORTS FC 27"
        (base / "base-Origin.SFT.50.0001620").mkdir(parents=True)
        (self.root / "EA Desktop" / "InstallData" / "Vacio").mkdir()

    def test_title_and_identifier_without_claiming_installation(self):
        data = app._ea_install_data()
        self.assertEqual(list(data.values()), [("EA SPORTS FC 27", "Origin.SFT.50.0001620")])
        games = app._ea_add_content_ids(app._ea_merge_visible_games([], ["EA SPORTS™ FC 27"]), data)
        self.assertEqual((games[0]["content_id"], games[0]["installed"]), ("Origin.SFT.50.0001620", False))

    def test_game_outside_the_default_folder_is_found(self):
        game = self.root / "Otra" / "EA SPORTS FC 27"
        (game / "__Installer").mkdir(parents=True)
        (game / "__Installer" / "installerdata.xml").write_text("<x/>"); (game / "FC27.exe").write_bytes(b"MZ")
        records = app._ea_install_data_records(app._ea_install_data(), [self.root / "Otra", self.root])
        self.assertEqual(len(records), 1)
        self.assertTrue(app._ea_resolve_records(records)[0]["installed"])


if __name__ == "__main__":
    unittest.main()

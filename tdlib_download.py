"""Telegram's native file-transfer client, with its own authorized session."""
import base64
import asyncio
import ctypes
import itertools
import json
import os
from pathlib import Path
import time


class TdlibError(Exception):
    def __init__(self, data):
        super().__init__(str(data.get("message") or "Error de la biblioteca nativa de Telegram"))
        self.code = data.get("code")


class TdlibClient:
    """Synchronous interface. The caller owns a single worker for this client."""

    def __init__(self, dll, data_dir, api_id, api_hash, database_key):
        directory = Path(data_dir)
        self.files_dir = directory / "files"
        self.database_dir = directory / "db"
        self.files_dir.mkdir(parents=True, exist_ok=True)
        self.database_dir.mkdir(parents=True, exist_ok=True)
        self.api_id = int(api_id)
        self.api_hash = api_hash
        self.database_key = base64.b64encode(database_key).decode("ascii")
        self.lib = ctypes.CDLL(str(Path(dll).resolve()))
        self.lib.td_create_client_id.argtypes = []
        self.lib.td_create_client_id.restype = ctypes.c_int
        self.lib.td_send.argtypes = [ctypes.c_int, ctypes.c_char_p]
        self.lib.td_send.restype = None
        self.lib.td_receive.argtypes = [ctypes.c_double]
        self.lib.td_receive.restype = ctypes.c_char_p
        self.lib.td_execute.argtypes = [ctypes.c_char_p]
        self.lib.td_execute.restype = ctypes.c_char_p
        self.lib.td_execute(b'{"@type":"setLogVerbosityLevel","new_verbosity_level":0}')
        self.id = self.lib.td_create_client_id()
        self.identifiers = itertools.count(1)
        self.authorization = None
        self.send("getAuthorizationState")

    def send(self, method, **data):
        key = next(self.identifiers)
        data.update({"@type": method, "@extra": key})
        self.lib.td_send(self.id, json.dumps(data).encode("utf-8"))
        return key

    def receive(self, timeout):
        raw = self.lib.td_receive(timeout)
        if raw:
            event = json.loads(raw)
            if event.get("@client_id", self.id) == self.id:
                if event["@type"] == "updateAuthorizationState":
                    self.authorization = event["authorization_state"]
                return event
        return None

    def request(self, method, *, timeout=25, updates=None, cancel_check=None, **data):
        key = self.send(method, **data)
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if cancel_check is not None and cancel_check():
                raise asyncio.CancelledError()
            event = self.receive(min(0.5, max(0, deadline - time.monotonic())))
            if cancel_check is not None and cancel_check():
                raise asyncio.CancelledError()
            if event is None:
                continue
            if event.get("@extra") == key:
                if event["@type"] == "error":
                    raise TdlibError(event)
                return event
            if updates is not None:
                updates(event)
        raise TimeoutError(f"Telegram no respondió a {method}.")

    def authorize(self, on_state, timeout=180, allow_pairing=True):
        last_state = None
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            self.receive(0.5)
            state = self.authorization or {}
            if state == last_state:
                continue
            last_state = state
            name = state.get("@type")
            if name == "authorizationStateWaitTdlibParameters":
                self.request(
                    "setTdlibParameters", api_id=self.api_id, api_hash=self.api_hash,
                    database_directory=str(self.database_dir), files_directory=str(self.files_dir),
                    database_encryption_key=self.database_key,
                    use_test_dc=False, use_file_database=True, use_chat_info_database=True,
                    use_message_database=False, use_secret_chats=False,
                    system_language_code="es", device_model="Telegram Vault",
                    system_version="Windows", application_version="4.39",
                )
            elif name == "authorizationStateWaitPhoneNumber":
                if not allow_pairing:
                    raise RuntimeError("El motor nativo de Telegram todavía no está vinculado.")
                self.request("requestQrCodeAuthentication", other_user_ids=[])
            elif name == "authorizationStateWaitOtherDeviceConfirmation":
                if not allow_pairing:
                    raise RuntimeError("El motor nativo de Telegram todavía no está vinculado.")
                on_state("qr", state["link"])
            elif name == "authorizationStateWaitPassword":
                if not allow_pairing:
                    raise RuntimeError("El motor nativo de Telegram requiere volver a vincularse.")
                on_state("password", "")
            elif name == "authorizationStateReady":
                on_state("ready", "")
                return
            elif name in ("authorizationStateClosing", "authorizationStateClosed"):
                raise RuntimeError("Se cerró la sesión del motor de descarga.")
        raise TimeoutError("Se agotó el tiempo para vincular Telegram.")

    def chat_document(self, channel_id, message_id, expected_size):
        link = f"https://t.me/c/{int(channel_id)}/{int(message_id)}"
        info = self.request("getMessageLinkInfo", url=link)
        message = info.get("message") or {}
        content = message.get("content") or {}
        if content.get("@type") not in ("messageDocument", "messageVideo", "messageAudio"):
            raise ValueError("El motor nativo no encontró el documento de Telegram.")
        field = content["@type"][7:].lower()
        file = content[field][field]
        size = file.get("size") or file.get("expected_size")
        if size != expected_size:
            raise ValueError("Telegram devolvió un archivo distinto al seleccionado.")
        return file

    def download(self, file, expected_size, progress):
        def on_update(update):
            if update["@type"] == "updateFile" and update["file"]["id"] == file["id"]:
                done = update["file"]["local"].get("downloaded_size", 0)
                progress(min(done, expected_size), expected_size)

        result = self.request(
            "downloadFile", file_id=file["id"], priority=32, offset=0, limit=0, synchronous=True,
            timeout=6 * 60 * 60, updates=on_update, cancel_check=getattr(progress, "cancel_check", None),
        )
        local = result["local"]
        path = Path(local["path"]).resolve()
        if (not local.get("is_downloading_completed") or not path.is_relative_to(self.files_dir.resolve())
                or not path.is_file() or path.stat().st_size != expected_size):
            raise IOError("El motor nativo no guardó una copia completa en su carpeta.")
        progress(expected_size, expected_size)
        return path

    def close(self):
        self.send("close")
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            self.receive(0.2)
            if (self.authorization or {}).get("@type") == "authorizationStateClosed":
                return

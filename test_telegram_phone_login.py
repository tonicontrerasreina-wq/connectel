"""Offline tests for Telegram phone/code login; never uses a real account."""
import asyncio
import threading
import types
import unittest
from unittest.mock import patch

from test_telegram_v4_27 import app


class SessionPasswordNeededError(Exception):
    pass


class PhoneCodeInvalidError(Exception):
    pass


class PhoneCodeExpiredError(Exception):
    pass


class PhoneLoginTests(unittest.TestCase):
    def backend(self, client):
        backend = app.TelegramBackend.__new__(app.TelegramBackend)
        backend.client = client
        backend.phone_login_state = ""
        backend.phone_code_hash = None
        backend.phone_login_number = None
        backend.qr_task = None
        backend.qr_login = None
        backend.qr_state = None
        backend.state_lock = threading.RLock()
        backend.qr_state = None
        backend.error = None
        backend._on_authorized = self._authorized
        backend.authorized_called = False
        return backend

    async def _authorized(self):
        self.authorized_called = True

    def test_requests_and_submits_code_without_desktop_or_mobile_app(self):
        class Client:
            async def is_user_authorized(self): return False
            async def send_code_request(self, phone):
                self.phone = phone
                return types.SimpleNamespace(phone_code_hash="hash-from-telegram")
            async def sign_in(self, **kwargs): self.sign_in_args = kwargs

        client = Client()
        backend = self.backend(client)
        asyncio.run(backend.request_phone_code("+34123456789"))
        self.assertEqual(backend.phone_login_state, "code")
        self.assertEqual(backend.phone_code_hash, "hash-from-telegram")
        asyncio.run(backend.submit_phone_code("12345"))
        self.assertEqual(client.sign_in_args, {
            "phone": "+34123456789", "code": "12345",
            "phone_code_hash": "hash-from-telegram",
        })
        self.assertTrue(self.authorized_called)
        self.assertIsNone(backend.phone_login_number)
        self.assertIsNone(backend.phone_code_hash)

    def test_two_step_verification_is_requested_after_code(self):
        class Client:
            async def sign_in(self, **kwargs): raise SessionPasswordNeededError()

        backend = self.backend(Client())
        backend.phone_login_number = "+34123456789"
        backend.phone_code_hash = "code-hash"
        with patch.object(app, "errors", types.SimpleNamespace(
            SessionPasswordNeededError=SessionPasswordNeededError,
            PhoneCodeInvalidError=PhoneCodeInvalidError,
            PhoneCodeExpiredError=PhoneCodeExpiredError,
        )):
            asyncio.run(backend.submit_phone_code("12345"))
        self.assertEqual(backend.phone_login_state, "password")
        self.assertFalse(getattr(self, "authorized_called", False))

    def test_rejects_non_international_phone_numbers(self):
        backend = self.backend(object())
        with self.assertRaisesRegex(ValueError, "formato internacional"):
            asyncio.run(backend.request_phone_code("123456"))


if __name__ == "__main__":
    unittest.main()

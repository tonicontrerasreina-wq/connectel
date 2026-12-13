import unittest
from pathlib import Path

ROOT = Path(__file__).parent
class TestQRAndLabels(unittest.TestCase):
    def test_qr_no_undefined_svg_function(self):
        src = (ROOT/'telegram_downloader.py').read_text(encoding='utf-8')
        self.assertNotIn('self.qr_svg = qr_svg(', src)
        self.assertIn('qr.add_data(self.qr_login.url)', src)
        self.assertIn('"matrix": matrix', src)
    def test_labels_present(self):
        src = (ROOT/'native_ui_windows.go').read_text(encoding='utf-8')
        self.assertIn('API ID (solo números)', src)
        self.assertIn('API Hash (letras y números)', src)
if __name__ == '__main__': unittest.main()

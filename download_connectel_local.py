"""Serve the built executable as a local attachment, not an inline preview."""

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

FILE = Path(r"C:\Users\Acont\Downloads\Connectel_lanzadores_detectados.exe")
PORT = 18745


class DownloadHandler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/Connectel_lanzadores_detectados.exe" or not FILE.is_file():
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Content-Disposition", 'attachment; filename="Connectel_lanzadores_detectados.exe"')
        self.send_header("Content-Length", str(FILE.stat().st_size))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        with FILE.open("rb") as source:
            while block := source.read(1024 * 1024):
                self.wfile.write(block)


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), DownloadHandler).serve_forever()

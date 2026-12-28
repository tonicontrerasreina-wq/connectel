import asyncio
import contextvars
import base64
import ctypes
import errno
import struct
import urllib.request
import urllib.error
import http.client
import ssl
from concurrent.futures import ThreadPoolExecutor, as_completed
from functools import lru_cache
import json
import hashlib
import math
import mimetypes
import os
import queue
import re
import secrets
import shutil
import tempfile
import subprocess
import sys
import tarfile
import threading
import time
import traceback
import uuid
import unicodedata
import xml.etree.ElementTree as ET
import zipfile
from types import SimpleNamespace
from datetime import timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse, quote, urlencode

try:
    import winreg
except ImportError:
    winreg = None

from telethon import TelegramClient, errors, events
import qrcode

APP_NAME = "TelegramFileDownloader"
APP_VERSION = "4.211.0"
DEFAULT_TELEGRAM_CHAT = "@connectel_telegram"
DEFAULT_TELEGRAM_TOPIC = "juegos"
TELEGRAM_GENERAL_TOPIC_ID = 1
APP_DIR = Path(os.getenv("APPDATA") or (Path.home() / ".config")) / APP_NAME
APP_DIR.mkdir(parents=True, exist_ok=True)
CONFIG_PATH = APP_DIR / "config.json"
SESSION_PATH = APP_DIR / "telegram"
LOG_PATH = APP_DIR / "app.log"

WINDOWS_RESERVED = {
    "CON", "PRN", "AUX", "NUL",
    *(f"COM{i}" for i in range(1, 10)),
    *(f"LPT{i}" for i in range(1, 10)),
}

ARCHIVE_EXTS = {".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz", ".iso"}
IMAGE_EXTS = {".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".tiff", ".heic"}
VIDEO_EXTS = {".mp4", ".mkv", ".avi", ".mov", ".webm", ".m4v", ".wmv"}
AUDIO_EXTS = {".mp3", ".flac", ".wav", ".ogg", ".m4a", ".aac", ".opus"}
APP_EXTS = {".exe", ".msi", ".apk", ".appx", ".msix", ".deb", ".rpm"}


def log(message):
    try:
        stamp = time.strftime("%Y-%m-%d %H:%M:%S")
        with LOG_PATH.open("a", encoding="utf-8") as fh:
            fh.write(f"[{stamp}] {message}\n")
    except Exception:
        pass


def safe_name(value: str, max_len: int = 140) -> str:
    value = re.sub(r'[<>:"/\\|?*\x00-\x1f]', "_", value or "")
    value = value.strip(" .") or "archivo"
    if Path(value).stem.upper() in WINDOWS_RESERVED:
        value = "_" + value
    if len(value) > max_len:
        suffix = Path(value).suffix
        value = value[:max(max_len - len(suffix), 1)] + suffix
    return value


def normalize_text(value: str) -> str:
    value = unicodedata.normalize("NFKD", value or "")
    value = "".join(ch for ch in value if not unicodedata.combining(ch))
    value = value.casefold()
    value = re.sub(r"[^a-z0-9]+", " ", value).strip()
    return value


def telegram_public_username(value: str) -> str:
    """Extract a public Telegram username from @name or a t.me URL.

    Private invite links (t.me/+hash and joinchat links) are deliberately not
    interpreted as public usernames and are never auto-joined.
    """
    raw = str(value or "").strip()
    if not raw:
        return ""
    candidate = raw
    if raw.startswith("@"):
        candidate = raw[1:]
    else:
        parsed = urlparse(raw if "://" in raw else "https://" + raw)
        host = (parsed.hostname or "").casefold()
        if host in {"t.me", "telegram.me", "www.t.me", "www.telegram.me"}:
            parts = [part for part in parsed.path.split("/") if part]
            if parts and parts[0].casefold() == "s":
                parts = parts[1:]
            if not parts or parts[0].startswith("+") or parts[0].casefold() == "joinchat":
                return ""
            candidate = parts[0]
        elif "://" in raw or "/" in raw:
            return ""
    if not re.fullmatch(r"[A-Za-z0-9_]{5,32}", candidate):
        return ""
    return candidate


def split_known_extensions(filename: str) -> str:
    """Strip download/container suffixes while keeping dots that are part of a title."""
    value = filename.strip()
    # Remove a normal file extension first.
    ext = Path(value).suffix
    if ext and 1 < len(ext) <= 8:
        value = value[:-len(ext)]
    # Handle names such as Game.part01.rar or Game.001.
    value = re.sub(r"(?i)(?:[._ -]+(?:rar|zip|7z|iso|bin|exe|msi))$", "", value)
    return value


def caption_game_title(caption: str) -> str:
    """Find the game's title in the text attached to the Telegram file.

    File names are often generic or contain repack identifiers. The uploader's
    own first meaningful caption line is a better display name. Ignore links,
    passwords and transfer instructions; never consult a fixed list of games.
    """
    if not caption:
        return ""
    for raw_line in str(caption).splitlines()[:8]:
        line = raw_line.strip()
        # Decorative emoji, bullets and Markdown headings commonly precede a title.
        line = re.sub(r"^[\s#*•·▪►▶🎮🎲📦📥💾⬇️✅🕹️]+", "", line).strip()
        line = re.sub(r"(?i)^(?:nombre\s+del\s+juego|nombre|t[ií]tulo|juego|game|title)\s*[:：=|\-]\s*", "", line).strip()
        line = line.strip(" *`_\t\r\n")
        if not line:
            continue
        low = normalize_text(line)
        if low in {"archivo", "juego", "game", "download", "descarga", "descargar", "instalar", "info", "informacion", "link", "enlace"}:
            continue
        if re.match(r"(?i)^(?:https?://|www\.|t\.me/|@|magnet:)", line):
            continue
        if re.match(r"(?i)^(?:password|contrase[nñ]a|clave|link|enlace|descarga|download|tama[nñ]o|size|instrucciones|nota|part(?:e)?|pt)\s*(?:[:：=|\-]|\d+\b)", line):
            continue
        if re.search(r"https?://|www\.|t\.me/", line, re.I):
            continue
        if len(line) > 120 or len(line) < 3 or not re.search(r"[\w]", line):
            continue
        # A single heading is normally the game title, not the archive filename.
        line = re.sub(r"(?i)[ ._\-–—]*(?:\[?fit[ ._\-]*girl(?:[ ._\-]+repack)?\]?|repack)[ ._\-–—]*$", "", line)
        line = re.sub(r"[\t ]+", " ", line).strip(" ._-–—")
        if len(line) >= 3:
            # Keep punctuation in the library's visible title (e.g. "Doom: ...").
            # Only the filesystem folder needs Windows filename sanitization.
            return re.sub(r"[\x00-\x1f]", " ", line).strip()
    return ""


@lru_cache(maxsize=8192)
def telegram_volume_info(filename: str):
    """Return (volume family, canonical basename, index, declared total).

    The basename is derived from Telegram's *real* filename. It must never
    include the message ID, or separate archive volumes become unextractable.
    None means a regular document (including setup.exe and data*.bin).
    """
    name = Path(str(filename or "")).name
    patterns = (
        ("numbered-archive", r"(?i)^(.*\.(?:7z|zip|rar))\.(\d{3,4})$", 1),
        ("rar-parts", r"(?i)^(.*?)\.part0*(\d{1,4})(?:[ ._-]*(?:of|de)[ ._-]*0*(\d{1,4}))?\.rar$", 1),
        ("numbered-parts", r"(?i)^(.*?)\.part0*(\d{1,4})(?:[ ._-]*(?:of|de)[ ._-]*0*(\d{1,4}))?\.(?:7z|zip)$", 1),
        ("legacy-rar", r"(?i)^(.*?)\.r(\d{2,3})$", 0),
    )
    for family, pattern, start in patterns:
        match = re.fullmatch(pattern, name)
        if match:
            # Legacy RAR .rar is first; .r00 is index 1, .r01 index 2...
            index = int(match.group(2)) + (1 if family == "legacy-rar" else 0)
            declared_total = int(match.group(3)) if match.lastindex and match.lastindex >= 3 and match.group(3) else None
            base = match.group(1)
            if family == "numbered-archive":
                base = re.sub(r"(?i)\.(?:7z|zip|rar)$", "", base)
            return family, normalize_text(base), index, declared_total
    if re.fullmatch(r"(?i).+\.rar", name):
        return "legacy-rar", normalize_text(name[:-4]), 0, None
    return None


def telegram_missing_volumes(items):
    """Detect provable missing volumes. Never guess the unknown last part."""
    groups = {}
    for item in items:
        info = telegram_volume_info(item.get("name") or "")
        if info:
            family, base, index, total = info
            # Legacy .rar without any .rNN is valid as a single RAR archive.
            groups.setdefault((family, base), {"numbers": set(), "totals": set()})
            groups[(family, base)]["numbers"].add(index)
            if total is not None:
                groups[(family, base)]["totals"].add(total)
    missing = set()
    for (family, _), group in groups.items():
        have = group["numbers"]
        if family == "legacy-rar" and have == {0}:
            continue
        if not have:
            continue
        expected_first = 0 if family == "legacy-rar" else 1
        last = max(have | group["totals"])
        missing.update(set(range(expected_first, min(last, 9999) + 1)) - have)
    return sorted(missing)


def _telegram_rebuild_summaries(items, by_game=None):
    """Reconcile captions across albums and actual multipart filenames.

    All pages share the same rebuild so an album straddling the 250-message
    page boundary is not split into unrelated games. No proximity-only merger
    is used: adjacent uploads can belong to entirely different games.
    """
    album_titles = {}
    volume_titles = {}
    for item in items:
        title = item.get("caption_title") or ""
        album = item.get("album_id")
        if album and title:
            album_titles.setdefault(album, set()).add(title)
        info = telegram_volume_info(item.get("name") or "")
        if info and title:
            volume_titles.setdefault((info[0], info[1]), []).append((int(item["id"]), title))
    for item in items:
        title = item.get("caption_title") or ""
        album = item.get("album_id")
        info = telegram_volume_info(item.get("name") or "")
        if not title and album and len(album_titles.get(album, ())) == 1:
            title = next(iter(album_titles[album]))
        if not title and info:
            # Generic filenames can recur years later in the same channel.
            # Only borrow a nearby caption; if conflicting titles exist,
            # keep the original filename-based group rather than guessing.
            candidates = {caption for mid, caption in volume_titles.get((info[0], info[1]), [])
                          if abs(mid - int(item["id"])) <= 250}
            if len(candidates) == 1:
                title = next(iter(candidates))
        if title:
            item["game"] = title
        # Keep the part number derived from the real file, not the caption.
        if info:
            item["part"] = info[2]
    if by_game is None:
        by_game = {}
    for item in items:
        by_game.setdefault(item.get("game") or "Sin agrupar", []).append(item)
    return {name: _telegram_game_summary(name, group) for name, group in by_game.items()}


def _telegram_game_summary(name, items):
    summary = {"name": name, "file_count": 0, "total_size": 0,
               "part_count": 0, "min_part": None, "max_part": None,
               "latest_date": None, "categories": {}, "missing_parts": []}
    for item in items:
        summary["file_count"] += 1
        summary["total_size"] += int(item.get("size") or 0)
        part = item.get("part")
        if part is not None:
            summary["part_count"] += 1
            summary["min_part"] = part if summary["min_part"] is None else min(summary["min_part"], part)
            summary["max_part"] = part if summary["max_part"] is None else max(summary["max_part"], part)
        date = item.get("date")
        if date and (not summary["latest_date"] or date > summary["latest_date"]):
            summary["latest_date"] = date
        cat = item.get("category") or "other"
        summary["categories"][cat] = summary["categories"].get(cat, 0) + 1
    summary["missing_parts"] = telegram_missing_volumes(items)
    return summary


def infer_game_group(filename: str, caption: str = "") -> tuple[str, int | None]:
    """Read the uploader's caption first, retaining a filename-based fallback.

    Parts still come from the actual filename so that multipart downloads can
    be sorted correctly even when every part shares the same game caption.
    """
    volume = telegram_volume_info(filename or "")
    raw = split_known_extensions(filename or "")
    part = volume[2] if volume else None
    if volume:
        # Strip the volume syntax BEFORE choosing the visible fallback name.
        name = str(filename or "")
        if volume[0] == "numbered-archive":
            raw = re.sub(r"(?i)\.(?:7z|zip|rar)\.\d{3,4}$", "", name)
        elif volume[0] == "rar-parts":
            raw = re.sub(r"(?i)\.part\d{1,4}(?:[ ._-]*(?:of|de)[ ._-]*\d{1,4})?\.rar$", "", name)
        elif volume[0] == "legacy-rar":
            raw = re.sub(r"(?i)\.(?:rar|r\d{2,3})$", "", name)
    part_patterns = [
        r"(?i)(?:[ ._\-–—]+)(?:fit[ ._\-]*girl(?:[ ._\-]+repack)?[ ._\-–—]*)?(?:part|parte|pt)[ ._\-]*0*(\d{1,4})(?:[ ._\-]*(?:of|de)[ ._\-]*\d{1,4})?\s*$",
        r"(?i)(?:[ ._\-–—]+)(?:part|parte|pt)[ ._\-]*0*(\d{1,4})(?:[ ._\-]*(?:of|de)[ ._\-]*\d{1,4})?\s*$",
        r"(?i)\.part0*(\d{1,4})$",
    ]
    base = raw
    for pat in part_patterns:
        m = re.search(pat, base)
        if m:
            part = int(m.group(1))
            base = base[:m.start()]
            break

    base = re.sub(r"(?i)[ ._\-–—]*(?:\[?fit[ ._\-]*girl(?:[ ._\-]+repack)?\]?|fitgirl(?:[ ._\-]+repack)?|repack)[ ._\-–—]*$", "", base)
    base = re.sub(r"[._]+", " ", base)
    base = re.sub(r"\s+", " ", base).strip(" ._-–—")
    title = caption_game_title(caption)
    if title:
        return title, part
    if not base:
        base = Path(filename or "Juego").stem or "Juego"
    return safe_name(base, 120), part


def game_folder_for_item(item: dict) -> str:
    return safe_name(item.get("game") or "Sin agrupar", 120)


def load_config():
    try:
        return json.loads(CONFIG_PATH.read_text(encoding="utf-8")) if CONFIG_PATH.exists() else {}
    except Exception:
        return {}


def save_config(config):
    temp = CONFIG_PATH.with_suffix(".tmp")
    temp.write_text(json.dumps(config, ensure_ascii=False, indent=2), encoding="utf-8")
    os.replace(temp, CONFIG_PATH)
    try:
        os.chmod(CONFIG_PATH, 0o600)
    except OSError:
        pass


@lru_cache(maxsize=2)
def _read_download_path(prefs, modified, size):
    data = json.loads(prefs.read_text(encoding="utf-8"))
    value = data.get("download_path") if isinstance(data, dict) else None
    if isinstance(value, str) and value and Path(value).is_absolute():
        return Path(value)


def default_download_folder(chat_name: str) -> Path:
    prefs = APP_DIR / "vault-preferences.json"
    try:
        stat = prefs.stat()
        selected = _read_download_path(prefs, stat.st_mtime_ns, stat.st_size)
        if selected:
            return selected
    except (OSError, ValueError):
        pass
    home = Path(os.environ.get("USERPROFILE") or Path.home())
    return home / "OneDrive" / "Documentos" / "Games"


class LowDiskSpace(RuntimeError):
    """The files fit, but extracting them may not: the user decides."""


def _readable_size(size):
    value = float(max(0, size))
    for unit in ("B", "KB", "MB", "GB"):
        if value < 1024:
            return f"{value:.0f} {unit}" if unit in ("B", "KB") else f"{value:.1f} {unit}"
        value /= 1024
    return f"{value:.1f} TB"


def _existing_parent(folder: Path) -> Path:
    folder = Path(folder)
    while not folder.exists() and folder != folder.parent:
        folder = folder.parent
    return folder


def download_space_needed(items, folder: Path):
    """Bytes still to be written, and the extra room used while extracting."""
    download = extraction = 0
    for item in items:
        size = int(item.get("size") or 0)
        name = str(item.get("download_name") or item.get("name") or "")
        target = Path(folder) / game_folder_for_item(item) / name
        stored = 0
        for path in (target, target.with_name(target.name + ".part")):
            try:
                # A .part file reserves its full size when the transfer starts.
                stored = max(stored, path.stat().st_size)
            except (OSError, ValueError):
                pass
        download += max(0, size - stored)
        if _archive_kind(Path(name)):
            extraction += size  # The archives are only deleted afterwards.
    return download, extraction


def check_download_space(items, folder: Path, reserved=0, force=False):
    try:
        place = _existing_parent(Path(folder))
        free = shutil.disk_usage(place).free - reserved
    except OSError:
        return  # An unreadable drive reports its own error when writing.
    download, extraction = download_space_needed(items, folder)
    margin = 200 * 1024 * 1024
    drive = place.drive or str(place)
    if download and download + margin > free:
        raise RuntimeError(
            f"No hay espacio suficiente en {drive}: la descarga ocupa {_readable_size(download)} "
            f"y quedan {_readable_size(free)} libres. Libera espacio o cambia la carpeta en Ajustes.")
    if not force and extraction and download + extraction + margin > free:
        raise LowDiskSpace(
            f"Puede faltar espacio en {drive}. La descarga cabe, pero al descomprimir hacen falta unos "
            f"{_readable_size(download + extraction)} en total y quedan {_readable_size(free)} libres.")


def enabled_vault_sources():
    try:
        value = json.loads((APP_DIR / "vault-preferences.json").read_text(encoding="utf-8"))
        enabled = value.get("enabled")
        if isinstance(enabled, dict):
            return {source for source, active in enabled.items() if active is True}
    except (OSError, ValueError, AttributeError):
        pass
    return {"telegram", "steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"}


def download_identity_path(download: Path, kind: str = "identity") -> Path:
    path_key = os.path.normcase(str(download.resolve())).encode("utf-8")
    directory = APP_DIR / "download-identities"
    directory.mkdir(parents=True, exist_ok=True)
    return directory / (hashlib.sha256(path_key).hexdigest() + f".{kind}.json")


def read_download_identity(download: Path, metadata: Path):
    try:
        return json.loads(metadata.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        legacy = download.with_name(download.name + ".telegramvault.json")
        try:
            value = json.loads(legacy.read_text(encoding="utf-8"))
            if isinstance(value, dict) and "message_id" in value and "size" in value and (
                "document_id" in value or value.get("imported_from_telegram_desktop") is True
            ):
                _atomic_write_json(metadata, value)
                legacy.unlink(missing_ok=True)
                return value
        except (OSError, ValueError):
            pass
        return {}


def _archive_kind(path: Path) -> str:
    """Return the archive family, including common multipart names."""
    name = path.name.casefold()
    if re.search(r"\.7z\.\d{3}$", name) or name.endswith(".7z"):
        return "7z"
    if re.search(r"\.zip\.\d{3}$", name) or name.endswith(".zip"):
        return "zip"
    if name.endswith(".rar") or re.search(r"\.r\d{2}$", name):
        return "rar"
    if name.endswith((".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz")):
        return "tar"
    return ""


def _is_first_archive_volume(path: Path) -> bool:
    """Avoid trying to extract every volume of a multipart archive."""
    name = path.name.casefold()
    m = re.search(r"(?:^|[ ._-])(?:part|parte|pt)[ ._-]*0*(\d+)(?:[ ._-]|\.)", name)
    if m:
        try:
            return int(m.group(1)) == 1
        except ValueError:
            pass
    m = re.search(r"\.(?:7z|zip)\.(\d{3})$", name)
    if m:
        return m.group(1) == "001"
    # Old-style RAR volumes: the .rar file is the entry point; .r00/.r01 are not.
    if re.search(r"\.r\d{2}$", name):
        return False
    return True


def _safe_member_target(root: Path, member_name: str) -> Path:
    """Reject archive members that would escape the extraction directory."""
    root_resolved = root.resolve()
    target = (root / member_name).resolve()
    try:
        target.relative_to(root_resolved)
    except ValueError as exc:
        raise RuntimeError(f"Archivo comprimido inseguro: {member_name}") from exc
    return target


def _extract_zip_safe(archive: Path, destination: Path):
    with zipfile.ZipFile(archive) as zf:
        for info in zf.infolist():
            _safe_member_target(destination, info.filename)
        zf.extractall(destination)


def _extract_tar_safe(archive: Path, destination: Path):
    with tarfile.open(archive, mode="r:*") as tf:
        for member in tf.getmembers():
            _safe_member_target(destination, member.name)
            # Do not follow links from an untrusted archive outside the game folder.
            if member.issym() or member.islnk():
                raise RuntimeError(f"El comprimido contiene un enlace no permitido: {member.name}")
        tf.extractall(destination)


def _find_extractor_commands(archive: Path, destination: Path):
    """Yield installed Windows extractors, strongest first."""
    candidates = []
    program_files = [x for x in (os.environ.get("ProgramFiles"), os.environ.get("ProgramFiles(x86)")) if x]
    if _archive_kind(archive) == "rar":
        # The console extractor avoids starting WinRAR's graphical window.
        for base in program_files:
            unrar = Path(base) / "WinRAR" / "UnRAR.exe"
            if unrar.is_file():
                candidates.append([str(unrar), "x", "-idq", "-o+", "-y", str(archive), str(destination) + os.sep])
    for exe in ("7z.exe", "7zz.exe", "7za.exe"):
        found = shutil.which(exe)
        if found:
            candidates.append([found, "x", "-y", "-aoa", f"-o{destination}", str(archive)])

    for base in program_files:
        seven = Path(base) / "7-Zip" / "7z.exe"
        if seven.exists():
            candidates.append([str(seven), "x", "-y", "-aoa", f"-o{destination}", str(archive)])
        winrar = Path(base) / "WinRAR" / "WinRAR.exe"
        if winrar.exists():
            candidates.append([str(winrar), "x", "-ibck", "-o+", str(archive), str(destination) + os.sep])

    for exe in ("unrar.exe", "rar.exe"):
        found = shutil.which(exe)
        if found:
            candidates.append([found, "x", "-o+", "-y", str(archive), str(destination) + os.sep])

    return candidates


def _archive_volumes(archive: Path) -> list:
    """Every volume of an archive in order, starting with the given one."""
    name = archive.name
    pattern = None
    first = 1
    match = re.match(r"(?is)^(.*(?:^|[ ._-])(?:part|parte|pt)[ ._-]*)(\d+)((?:[ ._-]|\.).*)$", name)
    split = re.match(r"(?is)^(.*\.(?:7z|zip)\.)(\d{3})$", name)
    if match and _archive_kind(archive) == "rar":
        pattern = re.compile(re.escape(match[1]) + r"(\d+)" + re.escape(match[3]) + "$", re.I)
    elif split:
        pattern = re.compile(re.escape(split[1]) + r"(\d{3})$", re.I)
    elif name.casefold().endswith(".rar"):
        # Old style: game.rar, game.r00, game.r01…
        pattern = re.compile(re.escape(name[:-4]) + r"\.r(\d{2})$", re.I)
        first = 0
    found = {}
    if pattern:
        for path in archive.parent.iterdir():
            number = pattern.match(path.name)
            if number and path.is_file():
                found[int(number[1])] = path
    for number in range(first, max(found, default=first - 1) + 1):
        if number not in found:
            raise RuntimeError(f"Falta la parte {number} de {archive.name}. Vuelve a descargar el juego.")
    volumes = [found[number] for number in sorted(found)]
    return ([archive] if first == 0 else []) + volumes or [archive]


def _windows_archive_library():
    """libarchive, included in Windows 10 and 11 for its own tar.exe."""
    lib = ctypes.CDLL(str(Path(os.environ.get("SystemRoot", r"C:\Windows")) / "System32" / "archiveint.dll"))
    pointer = ctypes.c_void_p
    for name, result, arguments in (
        ("archive_read_new", pointer, ()),
        ("archive_read_free", ctypes.c_int, (pointer,)),
        ("archive_read_support_filter_all", ctypes.c_int, (pointer,)),
        ("archive_read_support_format_all", ctypes.c_int, (pointer,)),
        ("archive_error_string", ctypes.c_char_p, (pointer,)),
        ("archive_read_next_header", ctypes.c_int, (pointer, ctypes.POINTER(pointer))),
        ("archive_read_data", ctypes.c_ssize_t, (pointer, ctypes.c_void_p, ctypes.c_size_t)),
        ("archive_entry_pathname_w", ctypes.c_wchar_p, (pointer,)),
        ("archive_entry_filetype", ctypes.c_uint, (pointer,)),
        ("archive_entry_size", ctypes.c_int64, (pointer,)),
        ("archive_entry_size_is_set", ctypes.c_int, (pointer,)),
        ("archive_entry_hardlink_w", ctypes.c_wchar_p, (pointer,)),
    ):
        function = getattr(lib, name)
        function.restype, function.argtypes = result, arguments
    return lib


def _extract_with_windows(archive: Path, destination: Path, cancel_check=None):
    """Extract RAR, 7z or split ZIP archives without any installed program.

    tar.exe itself is not used: it reads a single volume and still reports
    success, which would leave the game incomplete.
    """
    volumes = _archive_volumes(archive)
    lib = _windows_archive_library()
    handle = lib.archive_read_new()

    def check(code):
        if code < -20:  # ARCHIVE_WARN and better are usable.
            detail = (lib.archive_error_string(handle) or b"").decode("utf-8", "replace")
            if "encrypt" in detail.casefold() or "passphrase" in detail.casefold():
                raise RuntimeError("El archivo está protegido con contraseña.")
            raise RuntimeError(f"El archivo está dañado o incompleto ({detail or code}).")

    try:
        lib.archive_read_support_filter_all(handle)
        lib.archive_read_support_format_all(handle)
        if hasattr(lib, "archive_read_open_filenames_w"):
            opener, text, names = lib.archive_read_open_filenames_w, ctypes.c_wchar_p, [str(v) for v in volumes]
        else:  # Older Windows 10.
            opener, text = lib.archive_read_open_filenames, ctypes.c_char_p
            names = [str(v).encode("mbcs", "strict") for v in volumes]
        opener.restype = ctypes.c_int
        opener.argtypes = (ctypes.c_void_p, ctypes.POINTER(text), ctypes.c_size_t)
        check(opener(handle, (text * (len(names) + 1))(*names, None), 1 << 20))
        entry = ctypes.c_void_p()
        block = ctypes.create_string_buffer(1 << 20)
        while True:
            code = lib.archive_read_next_header(handle, ctypes.byref(entry))
            if code == 1:  # ARCHIVE_EOF
                return
            check(code)
            name = lib.archive_entry_pathname_w(entry)
            if not name:
                raise RuntimeError("El archivo contiene un nombre que no se puede leer.")
            target = _safe_member_target(destination, name)
            kind = lib.archive_entry_filetype(entry)
            if kind == 0o040000:
                target.mkdir(parents=True, exist_ok=True)
                continue
            if kind != 0o100000 or lib.archive_entry_hardlink_w(entry):
                raise RuntimeError(f"El comprimido contiene un enlace no permitido: {name}")
            target.parent.mkdir(parents=True, exist_ok=True)
            expected = lib.archive_entry_size(entry) if lib.archive_entry_size_is_set(entry) else None
            written = 0
            with open(target, "wb") as output:
                while True:
                    if cancel_check and cancel_check():
                        raise asyncio.CancelledError()
                    count = lib.archive_read_data(handle, block, len(block))
                    if count < 0:
                        check(min(count, -25))
                    if count == 0:
                        break
                    output.write(memoryview(block)[:count])
                    written += count
            if expected is not None and written != expected:
                raise RuntimeError(f"El archivo está dañado o incompleto ({name}).")
    finally:
        lib.archive_read_free(handle)


def _extract_archive(archive: Path, destination: Path, cancel_check=None):
    kind = _archive_kind(archive)
    destination.mkdir(parents=True, exist_ok=True)

    # Native Python paths are deterministic and let us validate member paths.
    if kind == "zip" and not re.search(r"\.zip\.\d{3}$", archive.name.casefold()):
        _extract_zip_safe(archive, destination)
        return
    if kind == "tar":
        _extract_tar_safe(archive, destination)
        return

    errors_seen = []
    for cmd in _find_extractor_commands(archive, destination):
        try:
            proc = subprocess.Popen(
                cmd,
                cwd=str(archive.parent),
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
                errors="replace",
                creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
            )
            started = time.monotonic()
            try:
                while True:
                    try:
                        output, _ = proc.communicate(timeout=0.25)
                        break
                    except subprocess.TimeoutExpired:
                        if cancel_check and cancel_check():
                            proc.kill()
                            proc.communicate()
                            raise asyncio.CancelledError()
                        if time.monotonic() - started > 60 * 120:
                            proc.kill()
                            proc.communicate()
                            raise TimeoutError("Tiempo máximo de extracción agotado")
            finally:
                if proc.poll() is None:
                    proc.kill()
                    proc.communicate()
            if proc.returncode == 0:
                return
            tail = (output or "")[-1200:].strip()
            errors_seen.append(f"{Path(cmd[0]).name}: {tail or 'código ' + str(proc.returncode)}")
        except Exception as exc:
            errors_seen.append(f"{Path(cmd[0]).name}: {exc}")

    if os.name == "nt":
        try:
            _extract_with_windows(archive, destination, cancel_check)
            return
        except Exception as exc:
            errors_seen.append(str(exc))

    detail = "; ".join(errors_seen[-2:])
    raise RuntimeError(f"No pude extraer {archive.name}." + (f" ({detail})" if detail else ""))


def _extract_downloaded_game(game_dir: Path, downloaded_paths, cancel_check=None):
    """Leave one playable game folder, removing archives only after extraction."""
    archives = sorted((Path(path) for path in downloaded_paths
                       if Path(path).is_file() and _archive_kind(Path(path))
                       and _is_first_archive_volume(Path(path))),
                      key=lambda path: path.name.casefold())
    if not archives:
        return None
    all_paths = [Path(path) for path in downloaded_paths]
    if any(not path.is_file() for path in all_paths):
        raise RuntimeError("Faltan archivos de la descarga; no se puede descomprimir todavía.")
    stage = Path(tempfile.mkdtemp(prefix=".connectel-extraer-", dir=game_dir))
    try:
        for archive in archives:
            if cancel_check and cancel_check():
                raise asyncio.CancelledError()
            _extract_archive(archive, stage, cancel_check)
        entries = list(stage.iterdir())
        if not entries:
            raise RuntimeError("El archivo comprimido está vacío; se conservan los originales.")
        # A common archive layout is Game/Game.exe. The outer Game directory is
        # redundant because game_dir already has the game name.
        content = entries[0] if len(entries) == 1 and entries[0].is_dir() else stage
        if content.is_symlink():
            raise RuntimeError("El comprimido contiene un enlace no permitido")
        for root, dirs, files in os.walk(content, followlinks=False):
            base = Path(root)
            relative = base.relative_to(content)
            target_dir = game_dir / relative
            for name in dirs + files:
                source = base / name
                if source.is_symlink() or not source.resolve().is_relative_to(content.resolve()):
                    raise RuntimeError(f"El comprimido contiene un enlace no permitido: {name}")
            if cancel_check and cancel_check():
                raise asyncio.CancelledError()
            target_dir.mkdir(parents=True, exist_ok=True)
            for name in files:
                os.replace(base / name, target_dir / name)
        # Every volume belongs to this completed download. Keep a volume if a
        # later part is missing or extraction failed, so it remains resumable.
        for path in all_paths:
            if _archive_kind(path) and path.parent.resolve() == game_dir.resolve():
                path.unlink()
        return game_dir
    finally:
        shutil.rmtree(stage, ignore_errors=True)


def _launch_downloaded_installer(game_dir: Path):
    """Run only an explicit game setup, never a random single executable."""
    installers = []
    for path in game_dir.rglob("*.exe"):
        if path.is_file() and _installer_score(path, game_dir) >= 8900:
            installers.append(path)
    if not installers:
        return None
    installers.sort(key=lambda path: (-_installer_score(path, game_dir), len(path.parts), str(path).casefold()))
    installer = installers[0]
    if os.name == "nt":
        before = _installed_game_signature(game_dir.name)
        try:
            process = subprocess.Popen([str(installer)], cwd=str(installer.parent))
        except OSError as exc:
            if getattr(exc, "winerror", None) != 740:
                raise
            # A manifest requesting administrator rights cannot be run without
            # Windows consent. ShellExecuteEx asks Windows to display UAC and
            # returns a process handle so cleanup can wait for completion.
            process = _start_elevated_installer(installer)
        if type(process).__module__ == "subprocess" or isinstance(process, _ShellProcess):
            threading.Thread(target=_watch_installer_and_cleanup,
                             args=(process, game_dir, before), daemon=True).start()
    return installer


class _ShellProcess:
    def __init__(self, handle):
        self.handle = handle

    def wait(self):
        kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel.WaitForSingleObject.argtypes = [ctypes.c_void_p, ctypes.c_uint32]
        kernel.WaitForSingleObject.restype = ctypes.c_uint32
        kernel.GetExitCodeProcess.argtypes = [ctypes.c_void_p, ctypes.POINTER(ctypes.c_uint32)]
        kernel.GetExitCodeProcess.restype = ctypes.c_int
        kernel.CloseHandle.argtypes = [ctypes.c_void_p]
        try:
            if kernel.WaitForSingleObject(self.handle, 0xFFFFFFFF) != 0:
                raise OSError(ctypes.get_last_error(), "No se pudo esperar al instalador")
            code = ctypes.c_uint32()
            if not kernel.GetExitCodeProcess(self.handle, ctypes.byref(code)):
                raise OSError(ctypes.get_last_error(), "No se pudo leer el estado del instalador")
            return code.value
        finally:
            kernel.CloseHandle(self.handle)


def _start_elevated_installer(installer: Path):
    from ctypes import wintypes

    class SHELLEXECUTEINFOW(ctypes.Structure):
        _fields_ = [("cbSize", wintypes.DWORD), ("fMask", wintypes.ULONG),
                    ("hwnd", wintypes.HWND), ("lpVerb", wintypes.LPCWSTR),
                    ("lpFile", wintypes.LPCWSTR), ("lpParameters", wintypes.LPCWSTR),
                    ("lpDirectory", wintypes.LPCWSTR), ("nShow", ctypes.c_int),
                    ("hInstApp", wintypes.HINSTANCE), ("lpIDList", ctypes.c_void_p),
                    ("lpClass", wintypes.LPCWSTR), ("hkeyClass", wintypes.HKEY),
                    ("dwHotKey", wintypes.DWORD), ("hIcon", wintypes.HANDLE),
                    ("hProcess", wintypes.HANDLE)]

    info = SHELLEXECUTEINFOW()
    info.cbSize = ctypes.sizeof(info)
    info.fMask = 0x00000040  # SEE_MASK_NOCLOSEPROCESS
    info.lpVerb = "runas"
    info.lpFile = str(installer)
    info.lpDirectory = str(installer.parent)
    info.nShow = 1
    shell = ctypes.WinDLL("shell32", use_last_error=True)
    shell.ShellExecuteExW.argtypes = [ctypes.POINTER(SHELLEXECUTEINFOW)]
    shell.ShellExecuteExW.restype = wintypes.BOOL
    if not shell.ShellExecuteExW(ctypes.byref(info)):
        error = ctypes.get_last_error()
        if error == 1223:
            raise RuntimeError("Se canceló el permiso de Windows para el instalador.")
        raise OSError(error, "No se pudo iniciar el instalador con permisos de Windows")
    if not info.hProcess:
        raise RuntimeError("Windows abrió el instalador sin devolver su proceso.")
    return _ShellProcess(info.hProcess)


def _installed_game_signature(game_name: str):
    """A conservative snapshot; never mistake an existing install for a new one."""
    prefs = APP_DIR / "vault-preferences.json"
    try:
        data = json.loads(prefs.read_text(encoding="utf-8"))
        root = Path(data.get("installed_path") or r"C:\Games")
        if not root.is_absolute() or not root.is_dir():
            return None
        target = next((p for p in root.iterdir()
                       if p.is_dir() and p.name.casefold() == game_name.casefold()), None)
        if target is None:
            return (root, None, ())
        exes = tuple(sorted((str(p.relative_to(target)), p.stat().st_size, p.stat().st_mtime_ns)
                            for p in target.rglob("*.exe") if p.is_file()
                            and _installer_score(p, target) < 8900))
        return (root, target, exes)
    except (OSError, ValueError, TypeError, AttributeError) as exc:
        log("No se pudo comprobar la carpeta instalada: " + str(exc))
        return None


def _watch_installer_and_cleanup(process, game_dir: Path, before):
    try:
        code = process.wait()
        if code != 0 or before is None:
            log(f"Instalador terminado ({code}); se conservan los archivos de {game_dir}")
            return
        # Give installers that spawn a child a short period to finish writing.
        stable_signature = None
        stable_checks = 0
        for _ in range(12):
            time.sleep(2)
            after = _installed_game_signature(game_dir.name)
            if (after and after[0] == before[0] and after[1] is not None
                    and after[1].resolve() != game_dir.resolve() and after[2]
                    and after[2] != before[2]):
                if after == stable_signature:
                    stable_checks += 1
                else:
                    stable_signature = after
                    stable_checks = 1
                if stable_checks < 3:
                    continue
                # The target contains a new or changed playable executable.
                # Only downloaded source folders under the configured root may
                # be removed; other locations are never touched here.
                download_root = default_download_folder("").resolve()
                if game_dir.parent.resolve() != download_root:
                    log(f"Carpeta de origen fuera de Descargas; se conserva: {game_dir}")
                    return
                if not (game_dir / ".connectel-download-source").is_file():
                    log(f"Carpeta sin marca de descarga de Connectel; se conserva: {game_dir}")
                    return
                shutil.rmtree(game_dir)
                log(f"Instalación comprobada; carpeta de origen eliminada: {game_dir}")
                return
            stable_signature = None
            stable_checks = 0
        log(f"No se confirmó una instalación nueva; se conserva: {game_dir}")
    except Exception as exc:
        log(f"No se pudo comprobar ni limpiar el instalador de {game_dir}: {exc}")


def _installer_score(path: Path, root: Path) -> int:
    if path.suffix.casefold() != ".exe":
        return -100000
    name = path.name.casefold()
    rel_parts = [p.casefold() for p in path.relative_to(root).parts[:-1]]
    bad_dirs = {
        "_commonredist", "redist", "redistributables", "directx", "vcredist",
        "support", "prerequisites", "prereq", "easyanticheat", "battleye",
    }
    if any(part in bad_dirs for part in rel_parts):
        return -10000
    if any(token in name for token in ("unins", "uninstall", "crash", "report", "updater", "update")):
        return -10000

    exact = {
        "setup.exe": 10000,
        "install.exe": 9800,
        "installer.exe": 9600,
        "autorun.exe": 9000,
    }
    score = exact.get(name, 0)
    if "setup" in name:
        score = max(score, 9200)
    if "install" in name:
        score = max(score, 9000)
    # Prefer an installer near the root over one buried in helper directories.
    score -= len(rel_parts) * 40
    return score


def _find_installer(root: Path):
    executables = []
    try:
        for path in root.rglob("*.exe"):
            if not path.is_file():
                continue
            score = _installer_score(path, root)
            if score > 0:
                executables.append((score, path))
    except OSError:
        pass
    if executables:
        executables.sort(key=lambda x: (-x[0], len(str(x[1])), str(x[1]).casefold()))
        return executables[0][1]

    # If the package contains exactly one plausible executable, use it as the
    # final fallback. Multiple arbitrary EXEs are deliberately not auto-launched.
    plausible = []
    try:
        for path in root.rglob("*.exe"):
            if path.is_file() and _installer_score(path, root) > -10000:
                plausible.append(path)
    except OSError:
        pass
    return plausible[0] if len(plausible) == 1 else None


def _postprocess_telegram_game(game_dir: Path, downloaded_paths):
    """Extract a downloaded game and launch its installer when unambiguous."""
    game_dir.mkdir(parents=True, exist_ok=True)
    archives = []
    for path in downloaded_paths:
        path = Path(path)
        if path.exists() and _archive_kind(path) and _is_first_archive_volume(path):
            archives.append(path)

    search_root = game_dir
    if archives:
        extract_root = game_dir / "Instalador"
        extract_root.mkdir(parents=True, exist_ok=True)
        for archive in sorted(archives, key=lambda p: p.name.casefold()):
            _extract_archive(archive, extract_root)
        search_root = extract_root

    installer = _find_installer(search_root) or _find_installer(game_dir)
    if not installer:
        return {"installer": "", "extracted": bool(archives)}

    if os.name == "nt":
        subprocess.Popen([str(installer)], cwd=str(installer.parent))
    return {"installer": str(installer), "extracted": bool(archives)}


def extension_for(message):
    file_obj = getattr(message, "file", None)
    if not file_obj:
        return ""
    name = getattr(file_obj, "name", None)
    if name:
        return Path(name).suffix.lower()
    return (getattr(file_obj, "ext", None) or "").lower()


def media_category(message):
    file_obj = getattr(message, "file", None)
    ext = extension_for(message)
    mime = (getattr(file_obj, "mime_type", None) or "").lower() if file_obj else ""
    if getattr(message, "photo", None) or mime.startswith("image/") or ext in IMAGE_EXTS:
        return "image"
    if getattr(message, "video", None) or mime.startswith("video/") or ext in VIDEO_EXTS:
        return "video"
    if getattr(message, "voice", None) or getattr(message, "audio", None) or mime.startswith("audio/") or ext in AUDIO_EXTS:
        return "audio"
    if ext in ARCHIVE_EXTS or telegram_volume_info(display_filename(message)):
        return "archive"
    if ext in APP_EXTS:
        return "app"
    if getattr(message, "document", None):
        return "document"
    return "other"


def display_filename(message):
    file_obj = getattr(message, "file", None)
    original = getattr(file_obj, "name", None) if file_obj else None
    if original:
        return safe_name(original, 180)
    ext = extension_for(message)
    cat = media_category(message)
    labels = {"image": "Imagen", "video": "Vídeo", "audio": "Audio", "archive": "Archivo", "app": "Aplicación"}
    return f"{labels.get(cat, 'Archivo')} {message.id}{ext}"


def target_filename(message):
    # Preserve original volume names: 123_game.part01.rar + 124_game.part02.rar
    # cannot be extracted as one archive by 7-Zip/WinRAR.
    return safe_name(display_filename(message), 190)


def human_chat_kind(dialog):
    if dialog.is_channel:
        return "Canal"
    if dialog.is_group:
        return "Grupo"
    if dialog.is_user:
        return "Privado"
    return "Chat"


PROVIDERS_CACHE_PATH = APP_DIR / "providers_cache.json"
EPIC_SESSION_PATH = APP_DIR / "epic_session.dat"
EPIC_PLAYTIME_PATH = APP_DIR / "epic_playtime.json"
STEAM_LIBRARY_SNAPSHOT_PATH = APP_DIR / "steam_public_library.json"
STEAM_TOKEN_URL = "https://store.steampowered.com/pointssummary/ajaxgetasyncconfig"

# Spacewar is Steam's internal Steamworks test app, not a library game.
# All other entries are classified dynamically from Steam's Game/Demo type;
# software and hardware are excluded by metadata rather than name blacklists.
STEAM_NON_LIBRARY_GAME_APPIDS = {480}
EPIC_CLIENT_ID = "34a02cf8f4414e29b15921876da36f9a"
EPIC_CLIENT_SECRET = "daafbccc737745039dffe53d94fc76cf"
EPIC_OAUTH_URL = "https://account-public-service-prod.ol.epicgames.com/account/api/oauth/token"
EPIC_LIBRARY_URL = "https://library-service.live.use1a.on.epicgames.com/library/api/public/items"
EPIC_ASSETS_URL = "https://launcher-public-service-prod06.ol.epicgames.com/launcher/api/public/assets/Windows"
EPIC_CATALOG_HOST = "catalog-public-service-prod06.ol.epicgames.com"
EPIC_TITLE_CACHE_PATH = APP_DIR / "epic-titles.json"

# Automatic library synchronisation. Provider APIs are intentionally polled at
# a conservative cadence, while cheap local cache changes are noticed much
# sooner. This keeps the library current without requiring the user to press
# Actualizar or open every launcher manually.
AUTO_LOCAL_WATCH_SECONDS = 5.0
AUTO_ONLINE_SYNC_SECONDS = 120.0
AUTO_EPIC_SYNC_SECONDS = 120.0
AUTO_STEAM_SYNC_SECONDS = 90.0
AUTO_UBISOFT_SYNC_SECONDS = 120.0


def load_provider_cache():
    try:
        data = json.loads(PROVIDERS_CACHE_PATH.read_text(encoding="utf-8"))
        if isinstance(data, dict):
            return data
    except Exception:
        pass
    return {}


def save_provider_cache(data):
    try:
        tmp = PROVIDERS_CACHE_PATH.with_suffix(".tmp")
        tmp.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
        os.replace(tmp, PROVIDERS_CACHE_PATH)
        try:
            os.chmod(PROVIDERS_CACHE_PATH, 0o600)
        except OSError:
            pass
    except Exception:
        log("No se pudo guardar cache de bibliotecas:\n" + traceback.format_exc())


def _data_blob(data: bytes):
    class DATA_BLOB(ctypes.Structure):
        _fields_ = [("cbData", ctypes.c_uint32), ("pbData", ctypes.POINTER(ctypes.c_ubyte))]
    if data:
        buf = (ctypes.c_ubyte * len(data)).from_buffer_copy(data)
        return DATA_BLOB(len(data), ctypes.cast(buf, ctypes.POINTER(ctypes.c_ubyte))), buf, DATA_BLOB
    return DATA_BLOB(0, None), None, DATA_BLOB


def dpapi_protect(data: bytes) -> bytes:
    if os.name != "nt":
        return data
    in_blob, in_buf, DATA_BLOB = _data_blob(data)
    out_blob = DATA_BLOB()
    crypt32 = ctypes.windll.crypt32
    kernel32 = ctypes.windll.kernel32
    if not crypt32.CryptProtectData(ctypes.byref(in_blob), None, None, None, None, 0, ctypes.byref(out_blob)):
        raise ctypes.WinError()
    try:
        return ctypes.string_at(out_blob.pbData, out_blob.cbData)
    finally:
        kernel32.LocalFree(out_blob.pbData)


def dpapi_unprotect(data: bytes) -> bytes:
    if os.name != "nt":
        return data
    in_blob, in_buf, DATA_BLOB = _data_blob(data)
    out_blob = DATA_BLOB()
    crypt32 = ctypes.windll.crypt32
    kernel32 = ctypes.windll.kernel32
    if not crypt32.CryptUnprotectData(ctypes.byref(in_blob), None, None, None, None, 0, ctypes.byref(out_blob)):
        raise ctypes.WinError()
    try:
        return ctypes.string_at(out_blob.pbData, out_blob.cbData)
    finally:
        kernel32.LocalFree(out_blob.pbData)


def load_epic_session():
    try:
        if not EPIC_SESSION_PATH.exists():
            return {}
        raw = dpapi_unprotect(EPIC_SESSION_PATH.read_bytes())
        obj = json.loads(raw.decode("utf-8"))
        return obj if isinstance(obj, dict) else {}
    except Exception:
        log("Epic session read failed:\n" + traceback.format_exc())
        return {}


def save_epic_session(obj):
    raw = json.dumps(obj, ensure_ascii=False).encode("utf-8")
    EPIC_SESSION_PATH.write_bytes(dpapi_protect(raw))
    try:
        os.chmod(EPIC_SESSION_PATH, 0o600)
    except OSError:
        pass


def http_json(url, *, method="GET", headers=None, data=None, timeout=25):
    hdr = {"User-Agent": f"TelegramVault/{APP_VERSION}"}
    hdr.update(headers or {})
    body = data
    if isinstance(data, dict):
        body = urlencode(data).encode("utf-8")
        hdr.setdefault("Content-Type", "application/x-www-form-urlencoded")
    req = urllib.request.Request(url, data=body, headers=hdr, method=method)
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode("utf-8"))


def find_steam_dir():
    candidates = []
    if winreg is not None:
        try:
            with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"Software\Valve\Steam") as key:
                for name in ("SteamPath", "InstallPath"):
                    try:
                        value, _ = winreg.QueryValueEx(key, name)
                        if value:
                            candidates.append(Path(str(value)))
                    except OSError:
                        pass
        except OSError:
            pass
    pf86 = os.environ.get("ProgramFiles(x86)")
    pf = os.environ.get("ProgramFiles")
    if pf86:
        candidates.append(Path(pf86) / "Steam")
    if pf:
        candidates.append(Path(pf) / "Steam")
    for c in candidates:
        if ((c / "appcache" / "appinfo.vdf").is_file() or
                any((c / "appcache" / "appinfo").glob("appinfo_*.vdf"))):
            return c
    return None


def steam_library_appids(steam_dir: Path):
    """Shared artwork-cache IDs; candidates only, never ownership proof."""
    cache = steam_dir / "appcache" / "librarycache"
    ids = set()
    if cache.is_dir():
        try:
            for entry in cache.iterdir():
                if entry.is_dir() and entry.name.isdigit():
                    ids.add(int(entry.name))
        except OSError:
            pass
    return ids


def steam_new_library_appids(steam_dir: Path):
    """New artwork directories created during this account's Steam session.

    Existing shared cache directories are not ownership evidence. Windows
    creation time lets us distinguish newly added library entries from old
    free games and demos whose artwork Steam later refreshes in place.
    """
    if sys.platform != "win32":
        return set()
    try:
        login_time = (steam_dir / "config" / "loginusers.vdf").stat().st_mtime
    except OSError:
        return set()
    cache = steam_dir / "appcache" / "librarycache"
    result = set()
    try:
        for entry in cache.iterdir():
            if not entry.is_dir() or not entry.name.isdigit():
                continue
            created = entry.stat().st_ctime
            if login_time - 60 <= created <= time.time() + 60:
                result.add(int(entry.name))
    except OSError:
        pass
    return result


def _vdf_named_block(text: str, key: str):
    """Return the raw body of a simple text-VDF object named *key*."""
    m = re.search(r'"' + re.escape(key) + r'"\s*\{', text, re.I)
    if not m:
        return ""
    i = m.end() - 1
    depth = 0
    in_string = False
    escaped = False
    body_start = i + 1
    for pos in range(i, len(text)):
        ch = text[pos]
        if in_string:
            if escaped:
                escaped = False
            elif ch == "\\":
                escaped = True
            elif ch == '"':
                in_string = False
            continue
        if ch == '"':
            in_string = True
        elif ch == '{':
            depth += 1
        elif ch == '}':
            depth -= 1
            if depth == 0:
                return text[body_start:pos]
    return ""


def steam_current_steamid64(steam_dir: Path):
    """Read the Steam account marked MostRecent (without spilling into other users)."""
    path = steam_dir / "config" / "loginusers.vdf"
    try:
        data = path.read_text(encoding="utf-8", errors="ignore")
    except OSError:
        return ""
    users = []
    for match in re.finditer(r'"(7656\d{13})"\s*\{', data):
        sid = match.group(1)
        # Parse only this user's VDF block. A fixed-length slice can run into the
        # NEXT user's MostRecent flag, silently selecting the wrong account.
        sub = _vdf_named_block(data[match.start():], sid)
        if not sub:
            continue
        def property_num(key):
            found = re.search(r'"' + key + r'"\s+"?(\d+)"?', sub, re.I)
            return int(found.group(1)) if found else 0
        users.append((property_num("MostRecent"), property_num("Timestamp"),
                      property_num("RememberPassword"), sid))
    users.sort(reverse=True)
    return users[0][3] if users else ""


def steam_account_appids(steam_dir: Path, steamid64: str):
    """Apps present in the signed-in account's local Steam config.

    This is not guaranteed to be the complete ownership ledger, but it provides a
    useful offline supplement to the public profile library.
    """
    if not steamid64 or not steamid64.isdigit():
        return set()
    account_id = int(steamid64) & 0xFFFFFFFF
    path = steam_dir / "userdata" / str(account_id) / "config" / "localconfig.vdf"
    try:
        text = path.read_text(encoding="utf-8", errors="ignore")
    except Exception:
        return set()
    block = _vdf_named_block(text, "apps")
    if not block:
        return set()
    return {int(x) for x in re.findall(r'^\s*"(\d+)"\s*\{', block, re.M)}


def steam_account_last_played(steam_dir: Path, steamid64: str):
    """LastPlayed timestamps from the active account's own Steam app records.

    Shared artwork and other signed-in users are never evidence of play.
    Steam may omit older or offline activity.
    """
    if not steamid64 or not steamid64.isdigit():
        return {}
    account_id = int(steamid64) & 0xFFFFFFFF
    path = steam_dir / "userdata" / str(account_id) / "config" / "localconfig.vdf"
    try:
        text = path.read_text(encoding="utf-8", errors="ignore")
    except OSError:
        return {}
    apps = _vdf_named_block(text, "apps")
    if not apps:
        return {}
    result = {}
    ceiling = int(time.time()) + 86400
    for match in re.finditer(r'^\s*"(\d+)"\s*\{', apps, re.M):
        appid = match.group(1)
        body = _vdf_named_block(apps[match.start():], appid)
        played = re.search(r'"LastPlayed"\s+"?(\d+)"?', body, re.I)
        if played:
            timestamp = int(played.group(1))
            if 946684800 <= timestamp <= ceiling:
                result[int(appid)] = timestamp
    return result


def steam_account_playtime_minutes(steam_dir: Path, steamid64: str):
    """Use Steam's per-app Playtime values for the active account only.

    The public games XML omits these values when game details are private.
    Local values are minutes and can lag behind sessions on another PC.
    """
    if not steamid64 or not steamid64.isdigit():
        return {}
    account_id = int(steamid64) & 0xFFFFFFFF
    path = steam_dir / "userdata" / str(account_id) / "config" / "localconfig.vdf"
    try:
        text = path.read_text(encoding="utf-8", errors="ignore")
    except OSError:
        return {}
    apps = _vdf_named_block(text, "apps")
    if not apps:
        return {}
    result = {}
    for match in re.finditer(r'^\s*"(\d+)"\s*\{', apps, re.M):
        body = _vdf_named_block(apps[match.start():], match.group(1))
        played = re.search(r'"Playtime"\s+"?(\d+)"?', body, re.I)
        if played:
            minutes = int(played.group(1))
            if 0 <= minutes < 60_000_000:
                result[int(match.group(1))] = minutes
    return result


def steam_account_license_state(steam_dir: Path, steamid64: str):
    """Return package licenses, app tickets and cached app nodes for the active account.

    Steam persists the signed-in account's license snapshot in localconfig.vdf.
    ``Licenses`` is keyed by package/subscription ID, while ``apptickets`` is keyed
    directly by AppID.  These are substantially better ownership signals than
    installed manifests or artwork cache folders.
    """
    if not steamid64 or not steamid64.isdigit():
        return set(), set(), set()
    account_id = int(steamid64) & 0xFFFFFFFF
    path = steam_dir / "userdata" / str(account_id) / "config" / "localconfig.vdf"
    try:
        text = path.read_text(encoding="utf-8", errors="ignore")
    except Exception:
        return set(), set(), set()

    package_ids = set()
    app_ticket_ids = set()
    app_node_ids = set()

    licenses = _vdf_named_block(text, "Licenses")
    if licenses:
        # License records are normally child objects keyed by package ID. Be
        # tolerant of scalar forms as Steam has changed this cache over time.
        package_ids.update(int(x) for x in re.findall(r'^\s*"(\d+)"\s*(?:\{|"[^\n]*")', licenses, re.M))

    tickets = _vdf_named_block(text, "apptickets")
    if tickets:
        # App tickets are attributes keyed by AppID on current clients, but old
        # clients have also represented them as child blocks.
        app_ticket_ids.update(int(x) for x in re.findall(r'^\s*"(\d+)"\s*(?:\{|"[^\n]*")', tickets, re.M))

    apps = _vdf_named_block(text, "apps")
    if apps:
        app_node_ids.update(int(x) for x in re.findall(r'^\s*"(\d+)"\s*\{', apps, re.M))

    return package_ids, app_ticket_ids, app_node_ids


class SteamProfileGames(dict):
    def __init__(self):
        super().__init__()
        self.playtime_minutes = {}


def steam_profile_library(steamid64: str):
    """Read the account's full visible Steam Games library without an API key."""
    if not steamid64:
        return {}, "No se pudo identificar la cuenta activa de Steam"
    url = f"https://steamcommunity.com/profiles/{steamid64}/games?tab=all&xml=1"
    try:
        req = urllib.request.Request(url, headers={"User-Agent": f"TelegramVault/{APP_VERSION}"})
        with urllib.request.urlopen(req, timeout=20) as resp:
            raw = resp.read()
            if b"<html" in raw[:512].lower() or b"<!doctype html" in raw[:512].lower():
                return {}, "Steam Community devolvió HTML; se utiliza la biblioteca local"
        root = ET.fromstring(raw)
    except Exception as exc:
        return {}, f"Steam Community no respondió: {type(exc).__name__}"
    error = (root.findtext("error") or "").strip()
    if error:
        return {}, "La biblioteca de Steam no es pública para esta consulta"
    out = SteamProfileGames()
    for g in root.findall("./games/game"):
        appid = (g.findtext("appID") or "").strip()
        name = (g.findtext("name") or "").strip()
        if appid.isdigit() and name:
            out[int(appid)] = name
            hours = (g.findtext("hoursOnRecord") or "").strip().replace(",", "")
            if hours:
                try:
                    value = float(hours)
                    if 0 <= value < 1000000:
                        out.playtime_minutes[int(appid)] = round(value * 60)
                except ValueError:
                    pass
    if not out:
        return {}, "Steam no devolvió juegos; revisa Privacidad > Detalles del juego"
    return out, f"{len(out)} juegos desde la biblioteca de la cuenta de Steam"


def _read_cstring(data: bytes, pos: int, limit: int, encoding="utf-8"):
    end = data.find(b"\0", pos, limit)
    if end < 0:
        raise ValueError("cadena VDF sin terminador")
    return data[pos:end].decode(encoding, errors="replace"), end + 1


def _read_wstring(data: bytes, pos: int, limit: int):
    end = pos
    while end + 1 < limit:
        if data[end] == 0 and data[end + 1] == 0:
            return data[pos:end].decode("utf-16-le", errors="replace"), end + 2
        end += 2
    raise ValueError("wstring VDF sin terminador")


def _parse_binary_vdf(data: bytes, pos: int, limit: int, strings: list[str]):
    out = {}
    while pos < limit:
        typ = data[pos]
        pos += 1
        if typ == 0x08:
            break
        if pos + 4 > limit:
            break
        key_idx = struct.unpack_from("<I", data, pos)[0]
        pos += 4
        key = strings[key_idx] if 0 <= key_idx < len(strings) else f"#{key_idx}"
        if typ == 0x00:
            value, pos = _parse_binary_vdf(data, pos, limit, strings)
        elif typ == 0x01:
            value, pos = _read_cstring(data, pos, limit)
        elif typ == 0x02:
            if pos + 4 > limit: break
            value = struct.unpack_from("<i", data, pos)[0]; pos += 4
        elif typ == 0x03:
            if pos + 4 > limit: break
            value = struct.unpack_from("<f", data, pos)[0]; pos += 4
        elif typ in (0x04, 0x06):
            if pos + 4 > limit: break
            value = struct.unpack_from("<I", data, pos)[0]; pos += 4
        elif typ == 0x05:
            value, pos = _read_wstring(data, pos, limit)
        elif typ == 0x07:
            if pos + 8 > limit: break
            value = struct.unpack_from("<Q", data, pos)[0]; pos += 8
        elif typ == 0x0A:
            if pos + 8 > limit: break
            value = struct.unpack_from("<q", data, pos)[0]; pos += 8
        else:
            raise ValueError(f"tipo VDF desconocido 0x{typ:02x}")
        out[key] = value
    return out, pos


def parse_steam_appinfo(appinfo_path: Path, wanted: set[int], allowed_types=frozenset(("game", "demo", "playtest", "beta"))):
    """Return ``(accepted, classified)`` for Steam Library candidates.

    ``accepted`` maps AppID -> name only for app types that belong in the
    Library's Juegos view for Vault: ``game`` and ``demo``. ``classified`` is
    every wanted AppID whose local appinfo record was parsed with an explicit
    type, including hardware/software/tools/DLC. This distinction matters: a
    locally-classified Hardware app must stay rejected and must NOT be sent to
    the Store fallback as if its type were unknown.
    """
    if not wanted:
        return {}, set()
    if appinfo_path.is_dir():
        return parse_steam_appinfo_shards(appinfo_path, wanted, allowed_types)
    data = appinfo_path.read_bytes()
    if len(data) < 8:
        return {}, set()

    magic, _universe = struct.unpack_from("<II", data, 0)
    APPINFO_V40 = 0x07564428
    APPINFO_V41 = 0x07564429

    strings = None
    if magic == APPINFO_V41:
        if len(data) < 16:
            return {}, set()
        apps_end = struct.unpack_from("<Q", data, 8)[0]
        if apps_end < 16 or apps_end >= len(data):
            raise ValueError("tabla de cadenas de Steam inválida")
        count = struct.unpack_from("<I", data, apps_end)[0]
        strings = []
        p = apps_end + 4
        for _ in range(count):
            text, p = _read_cstring(data, p, len(data))
            strings.append(text)
        pos = 16
    elif magic == APPINFO_V40:
        apps_end = len(data)
        pos = 8
    else:
        raise ValueError(f"appinfo.vdf versión no compatible: 0x{magic:08x}")

    result = {}
    classified = set()
    ENTRY_HEADER_SIZE = 68
    while pos + ENTRY_HEADER_SIZE <= apps_end:
        entry_start = pos
        appid = struct.unpack_from("<I", data, entry_start)[0]
        if appid == 0:
            break
        size = struct.unpack_from("<I", data, entry_start + 4)[0]
        if size < 60:
            raise ValueError(f"entrada appinfo inválida para AppID {appid}")
        end = entry_start + 8 + size
        if end > apps_end or end <= entry_start:
            raise ValueError(f"entrada appinfo fuera de rango para AppID {appid}")

        if appid in wanted:
            data_start = entry_start + ENTRY_HEADER_SIZE
            try:
                if strings is None:
                    obj, _ = _parse_binary_vdf_inline(data, data_start, end)
                else:
                    obj, _ = _parse_binary_vdf(data, data_start, end, strings)

                if not isinstance(obj, dict):
                    obj = {}
                appinfo = obj.get("appinfo")
                if not isinstance(appinfo, dict):
                    appinfo = obj
                common = appinfo.get("common") if isinstance(appinfo, dict) else None
                if not isinstance(common, dict):
                    common = {}

                name = str(common.get("name") or "").strip()
                app_type = str(common.get("type") or "").strip().casefold()
                if app_type:
                    classified.add(appid)
                if name and app_type in allowed_types:
                    result[appid] = name
            except Exception:
                pass
        pos = end
    return result, classified


def parse_steam_appinfo_shards(directory: Path, wanted: set[int], allowed_types):
    """Read Steam's v42 sharded appinfo, parsing only shards needed by AppIDs."""
    def shard_for(appid):
        value = appid & 0xFFFFFFFF
        value ^= value >> 16
        value = (value * 0x85EBCA6B) & 0xFFFFFFFF
        value ^= value >> 13
        value = (value * 0xC2B2AE35) & 0xFFFFFFFF
        value ^= value >> 16
        return value & 0xFF

    shards = {}
    for appid in wanted:
        shards.setdefault(shard_for(appid), set()).add(appid)
    accepted, classified = {}, set()
    for shard, ids in shards.items():
        path = directory / f"appinfo_{shard:02x}.vdf"
        try:
            data = path.read_bytes()
        except OSError:
            continue
        if len(data) < 44 or struct.unpack_from("<I", data)[0] != 0x0756442A:
            continue
        index, shard_count, app_count, index_bytes, key_count = struct.unpack_from("<IIIII", data, 8)
        if index != shard or shard_count != 256 or app_count > 100000 or key_count > 1000000:
            continue
        pos = 44
        entries = []
        for _ in range(app_count):
            if pos + 16 > len(data):
                raise ValueError(f"índice appinfo v42 truncado: {path.name}")
            appid, _, length, extra = struct.unpack_from("<IIII", data, pos)
            pos += 16 + extra
            if pos > len(data) or length < 20:
                raise ValueError(f"entrada appinfo v42 inválida: {path.name}")
            entries.append((appid, length))
        if pos != 44 + index_bytes:
            raise ValueError(f"índice appinfo v42 inconsistente: {path.name}")
        strings = []
        for _ in range(key_count):
            key, pos = _read_cstring(data, pos, len(data))
            strings.append(key)
        for appid, length in entries:
            end = pos + length
            if end > len(data):
                raise ValueError(f"datos appinfo v42 truncados: {path.name}")
            if appid in ids:
                try:
                    obj, _ = _parse_binary_vdf(data, pos + 20, end, strings)
                    info = obj.get("appinfo", obj) if isinstance(obj, dict) else {}
                    common = info.get("common", {}) if isinstance(info, dict) else {}
                    name = str(common.get("name") or "").strip()
                    app_type = str(common.get("type") or "").strip().casefold()
                    if app_type:
                        classified.add(appid)
                    if name and app_type in allowed_types:
                        accepted[appid] = name
                except (ValueError, KeyError, TypeError):
                    pass
            pos = end
    return accepted, classified



def _parse_binary_vdf_inline(data: bytes, pos: int, limit: int):
    """Parse one classic (inline-key) binary VDF object and return (dict, new_pos).

    packageinfo.vdf uses this KeyValues1 binary encoding.  The parser is kept
    deliberately small because Telegram Vault only needs package -> appid
    relationships, but it understands every scalar type used by Steam's cache.
    """
    root = {}
    stack = [root]
    while pos < limit:
        typ = data[pos]
        pos += 1
        if typ == 0x08:  # end object / end document
            if len(stack) > 1:
                stack.pop()
                continue
            return root, pos

        key, pos = _read_cstring(data, pos, limit)
        if typ == 0x00:
            child = {}
            stack[-1][key] = child
            stack.append(child)
        elif typ == 0x01:
            value, pos = _read_cstring(data, pos, limit)
            stack[-1][key] = value
        elif typ == 0x02:
            if pos + 4 > limit:
                raise ValueError("int32 VDF truncado")
            stack[-1][key] = struct.unpack_from("<i", data, pos)[0]
            pos += 4
        elif typ == 0x03:
            if pos + 4 > limit:
                raise ValueError("float VDF truncado")
            stack[-1][key] = struct.unpack_from("<f", data, pos)[0]
            pos += 4
        elif typ in (0x04, 0x06):
            if pos + 4 > limit:
                raise ValueError("uint32 VDF truncado")
            stack[-1][key] = struct.unpack_from("<I", data, pos)[0]
            pos += 4
        elif typ == 0x05:
            value, pos = _read_wstring(data, pos, limit)
            stack[-1][key] = value
        elif typ == 0x07:
            if pos + 8 > limit:
                raise ValueError("uint64 VDF truncado")
            stack[-1][key] = struct.unpack_from("<Q", data, pos)[0]
            pos += 8
        elif typ == 0x0A:
            if pos + 8 > limit:
                raise ValueError("int64 VDF truncado")
            stack[-1][key] = struct.unpack_from("<q", data, pos)[0]
            pos += 8
        else:
            raise ValueError(f"tipo VDF clásico desconocido 0x{typ:02x}")
    raise ValueError("VDF binario incompleto")


def steam_package_index(steam_dir: Path):
    """Return ``package_id -> set(AppID)`` from Steam's package metadata cache."""
    path = steam_dir / "appcache" / "packageinfo.vdf"
    if not path.is_file():
        return {}
    data = path.read_bytes()
    if len(data) < 12:
        return {}
    magic = struct.unpack_from("<I", data, 0)[0]
    version = magic & 0xFF
    # packageinfo magic is 0x06555627/0x06555628 (v39/v40). 4.7 had
    # these middle bytes swapped, so this parser was silently discarded.
    if (magic >> 8) != 0x065556 or version not in (39, 40):
        raise ValueError(f"packageinfo.vdf versión no compatible: 0x{magic:08x}")

    packages = {}
    pos = 8
    limit = len(data)
    while pos + 4 <= limit:
        package_id = struct.unpack_from("<I", data, pos)[0]
        pos += 4
        if package_id == 0xFFFFFFFF:
            break
        header = 20 + 4 + (8 if version >= 40 else 0)
        if pos + header > limit:
            break
        pos += header
        obj, pos = _parse_binary_vdf_inline(data, pos, limit)
        package = obj.get(str(package_id)) if isinstance(obj, dict) else None
        if not isinstance(package, dict):
            package = obj if isinstance(obj, dict) else {}
        ids = package.get("appids")
        appids = set()
        if isinstance(ids, dict):
            for value in ids.values():
                try:
                    appid = int(value)
                except (TypeError, ValueError):
                    continue
                if appid > 0:
                    appids.add(appid)
        packages[package_id] = appids
    return packages


def steam_package_appids(steam_dir: Path):
    """Compatibility helper returning every AppID present in packageinfo.vdf."""
    out = set()
    for ids in steam_package_index(steam_dir).values():
        out.update(ids)
    return out


def steam_store_app_names(appids, allowed_types=frozenset(("game", "demo", "playtest", "beta"))):
    """Best-effort public Store lookup for AppIDs missing from local appinfo."""
    ids = sorted({int(x) for x in appids if int(x) > 0})[:250]
    if not ids:
        return {}

    def one(appid):
        url = f"https://store.steampowered.com/api/appdetails?appids={appid}&l=spanish"
        try:
            req = urllib.request.Request(url, headers={"User-Agent": f"TelegramVault/{APP_VERSION}"})
            with urllib.request.urlopen(req, timeout=6) as resp:
                payload = json.loads(resp.read().decode("utf-8", errors="replace"))
            rec = payload.get(str(appid), {}) if isinstance(payload, dict) else {}
            data = rec.get("data") if isinstance(rec, dict) and rec.get("success") else None
            if not isinstance(data, dict):
                return appid, ""
            app_type = str(data.get("type") or "").strip().lower()
            name = str(data.get("name") or "").strip()
            return appid, name if name and app_type in allowed_types else ""
        except Exception:
            return appid, ""

    result = {}
    workers = min(8, len(ids))
    with ThreadPoolExecutor(max_workers=max(workers, 1)) as pool:
        futures = [pool.submit(one, appid) for appid in ids]
        for fut in as_completed(futures):
            appid, name = fut.result()
            if name:
                result[appid] = name
    return result


def steam_only_library_games(steam_dir: Path, candidates: dict):
    """Keep Steam games, demos and playable betas, never Hardware/software.

    Local ``appinfo.vdf`` is authoritative whenever it has an explicit type.
    Only truly unclassified/missing AppIDs are sent to the Store fallback. This
    prevents a local Hardware/Tool/Application entry from being accidentally
    resurrected by a looser remote classification.
    """
    normalized = {}
    for raw_id, raw_name in (candidates or {}).items():
        try:
            appid = int(raw_id)
        except (TypeError, ValueError):
            continue
        if appid > 0 and _steam_library_game_allowed(appid, raw_name):
            normalized[appid] = str(raw_name or "").strip()
    if not normalized:
        return {}, 0, 0

    ids = set(normalized)
    local = {}
    classified = set()
    appinfo = steam_dir / "appcache" / "appinfo.vdf" if steam_dir else Path("/__telegramvault_no_steam_appinfo__")
    if not appinfo.is_file() and steam_dir:
        appinfo = steam_dir / "appcache" / "appinfo"
    if appinfo.is_file() or appinfo.is_dir():
        try:
            local, classified = parse_steam_appinfo(appinfo, ids)
        except Exception as exc:
            log(f"Steam appinfo game/demo/beta validation failed: {type(exc).__name__}: {exc}")

    # Store fallback is only for IDs appinfo genuinely could not classify.
    # IDs classified locally as Hardware/Application/Tool/DLC stay rejected.
    missing = ids.difference(classified)
    remote = steam_store_app_names(missing) if missing else {}
    confirmed = dict(local)
    confirmed.update(remote)

    # Preserve Steam's account-facing localized name when present, but only after
    # the AppID has been independently confirmed as a real Game.
    out = {}
    for appid in ids:
        if appid not in confirmed:
            continue
        name = normalized.get(appid) or confirmed.get(appid) or ""
        if name and _steam_library_game_allowed(appid, name):
            out[appid] = name
    return out, len(local), len(remote)


def steam_user_cache_appids(steam_dir: Path, steamid64: str):
    """Return only AppIDs from the active user's *Library* metadata cache.

    This intentionally does not read the broad ``apps`` nodes from localconfig or
    sharedconfig: those stores also contain software/tools and historical entries.
    For the Steam provider, Vault must mirror Steam > Biblioteca > Juegos, not every
    AppID for which the account has ever had metadata.
    """
    if not steamid64 or not steamid64.isdigit():
        return set()
    account_id = int(steamid64) & 0xFFFFFFFF
    cache = steam_dir / "userdata" / str(account_id) / "config" / "librarycache"
    ids = set()
    if cache.is_dir():
        try:
            for f in cache.iterdir():
                stem = f.stem
                if stem.isdigit():
                    ids.add(int(stem))
        except OSError:
            pass
    return ids


def steam_hidden_appids(steam_dir: Path, steamid64: str):
    """Apps that the active user intentionally hid from Steam's normal Library.

    Being hidden is NOT the same as no longer having a license.  Both current
    localconfig and legacy Steam Cloud/sharedconfig forms are checked; neither
    file is used as positive ownership evidence.
    """
    if not steamid64 or not steamid64.isdigit():
        return set()
    account_id = int(steamid64) & 0xFFFFFFFF
    user = steam_dir / "userdata" / str(account_id)
    files = (
        user / "config" / "localconfig.vdf",
        user / "config" / "sharedconfig.vdf",
        user / "7" / "remote" / "sharedconfig.vdf",
    )
    hidden = set()
    for path in files:
        try:
            text = path.read_text(encoding="utf-8", errors="ignore")
        except OSError:
            continue
        apps = _vdf_named_block(text, "apps")
        if not apps:
            continue
        # Each entry's own block must carry Hidden=1; a sibling's flag cannot
        # hide unrelated titles. Nested numeric keys are not ownership records.
        for m in re.finditer(r'^\s*"(\d+)"\s*\{', apps, re.M):
            appid = int(m.group(1))
            body = _vdf_named_block(apps[m.start():], m.group(1))
            if re.search(r'(?mi)^\s*"hidden"\s+"?(?:1|true)"?\s*$', body):
                hidden.add(appid)
    return hidden


def steam_save_current_snapshot(steamid64: str, games: dict):
    """Persist only a successful fresh account view, never the local history."""
    if not steamid64 or not steamid64.isdigit():
        return
    try:
        previous = steam_load_current_snapshot(steamid64)
        removed = steam_load_snapshot_removed(steamid64)
        removed.update(set(previous) - set(games))
        removed.difference_update(games)
        data = {
            "account": steamid64,
            "updated": int(time.time()),
            "source": "steam_profile",
            "games": {str(appid): str(name) for appid, name in games.items()},
            "removed": sorted(removed),
        }
        tmp = STEAM_LIBRARY_SNAPSHOT_PATH.with_suffix('.tmp')
        tmp.write_text(json.dumps(data, ensure_ascii=False), encoding="utf-8")
        os.replace(tmp, STEAM_LIBRARY_SNAPSHOT_PATH)
    except OSError as exc:
        log(f"No se pudo guardar el estado de Steam: {exc}")


def steam_load_current_snapshot(steamid64: str):
    """On a network outage, use the last account list instead of old licenses."""
    if not steamid64 or not steamid64.isdigit():
        return {}
    try:
        data = json.loads(STEAM_LIBRARY_SNAPSHOT_PATH.read_text(encoding="utf-8"))
        # Older snapshots could include titles inferred from the machine-wide
        # artwork cache. Their provenance cannot be checked after the fact.
        if data.get("account") != steamid64 or data.get("source") != "steam_profile":
            return {}
        return {int(k): str(v) for k, v in data.get("games", {}).items()
                if str(k).isdigit() and int(k) > 0 and v}
    except (OSError, ValueError, AttributeError, TypeError):
        return {}


def steam_load_snapshot_removed(steamid64: str):
    """Titles explicitly absent from a newer account result stay absent offline."""
    if not steamid64 or not steamid64.isdigit():
        return set()
    try:
        data = json.loads(STEAM_LIBRARY_SNAPSHOT_PATH.read_text(encoding="utf-8"))
        if data.get("account") != steamid64 or data.get("source") != "steam_profile":
            return set()
        return {int(i) for i in data.get("removed", []) if str(i).isdigit() and int(i) > 0}
    except (OSError, ValueError, AttributeError, TypeError):
        return set()


def steam_local_missing_demos(steam_dir: Path, local_names: dict, online_names: dict,
                              account_cache_ids=()):
    """Recover account-scoped demos that owned-games endpoints often omit.

    Never use old metadata to resurrect *regular games* absent from a fresh
    online account list: their licenses might have been removed.
    """
    # Steam's public games feed can omit demos and playtests, and its per-user Library cache
    # can contain a newly added demo before localconfig has an app node for it.
    # Cache entries are only candidates: require an explicit Demo type below.
    extra = (set(local_names) | set(account_cache_ids)) - set(online_names)
    if not extra:
        return {}
    appinfo = steam_dir / "appcache" / "appinfo.vdf"
    if not appinfo.is_file():
        appinfo = steam_dir / "appcache" / "appinfo"
    demos = {}
    classified = set()
    if appinfo.is_file() or appinfo.is_dir():
        try:
            demos, classified = parse_steam_appinfo(appinfo, extra, frozenset(("demo", "playtest", "beta")))
        except Exception as exc:
            log(f"Steam demo validation failed: {type(exc).__name__}: {exc}")
    unknown = extra - classified
    if unknown:
        demos.update(steam_store_app_names(unknown, frozenset(("demo", "playtest", "beta"))))
    return {appid: local_names.get(appid) or name for appid, name in demos.items()}


def steam_fallback_installed(steam_dir: Path):
    games = {}
    roots = [steam_dir]
    libfile = steam_dir / "steamapps" / "libraryfolders.vdf"
    try:
        text = libfile.read_text(encoding="utf-8", errors="ignore")
        for m in re.finditer(r'"path"\s+"([^"]+)"', text):
            roots.append(Path(m.group(1).replace("\\\\", "\\")))
    except Exception:
        pass
    for root in roots:
        appdir = root / "steamapps"
        if not appdir.is_dir():
            continue
        for mf in appdir.glob("appmanifest_*.acf"):
            try:
                txt = mf.read_text(encoding="utf-8", errors="ignore")
                mid = re.search(r'"appid"\s+"(\d+)"', txt)
                mn = re.search(r'"name"\s+"([^"]+)"', txt)
                if mid and mn:
                    games[int(mid.group(1))] = mn.group(1)
            except Exception:
                pass
    return games


def steam_installed_games(steam_dir: Path):
    """Return installed Steam app ids with their names and install roots."""
    installed = {}
    roots = [steam_dir]
    libfile = steam_dir / "steamapps" / "libraryfolders.vdf"
    try:
        text = libfile.read_text(encoding="utf-8", errors="ignore")
        for m in re.finditer(r'"path"\s+"([^"]+)"', text):
            root = Path(m.group(1).replace("\\\\", "\\"))
            if root not in roots:
                roots.append(root)
    except Exception:
        pass
    for root in roots:
        appdir = root / "steamapps"
        if not appdir.is_dir():
            continue
        for mf in appdir.glob("appmanifest_*.acf"):
            try:
                txt = mf.read_text(encoding="utf-8", errors="ignore")
                mid = re.search(r'"appid"\s+"(\d+)"', txt)
                mn = re.search(r'"name"\s+"([^"]+)"', txt)
                inst = re.search(r'"installdir"\s+"([^"]+)"', txt)
                if mid:
                    appid = int(mid.group(1))
                    state = re.search(r'"StateFlags"\s+"(\d+)"', txt, re.I)
                    flags = int(state.group(1)) if state else None
                    busy = flags is not None and (not (flags & 4) or bool(flags & (256 | 512 | 1024 | 131072 | 262144 | 524288 | 1048576 | 2097152 | 4194304)))
                    total = re.search(r'"BytesToDownload"\s+"(\d+)"', txt, re.I)
                    done = re.search(r'"BytesDownloaded"\s+"(\d+)"', txt, re.I)
                    progress = None
                    if busy and total and done and int(total.group(1)) > 0:
                        progress = min(99.9, max(0.0, 100.0 * int(done.group(1)) / int(total.group(1))))
                    installed[appid] = {
                        "name": mn.group(1) if mn else str(appid),
                        "path": str(appdir / "common" / inst.group(1)) if inst else "",
                        "installing": bool(busy), "install_progress": progress,
                    }
            except Exception:
                pass
    return installed



def _steam_library_game_allowed(appid: int, name: str = ""):
    """Final guard for Steam > Biblioteca > Juegos.

    AppID 480 (Spacewar) is a Steamworks SDK/test application that often leaks
    into app caches.  It must never be treated as a user's normal library game.
    The name checks are only a defensive complement; appinfo/store type=game is
    still required elsewhere.
    """
    try:
        appid = int(appid)
    except (TypeError, ValueError):
        return False
    if appid in STEAM_NON_LIBRARY_GAME_APPIDS:
        return False
    # Hardware / tools / software are ruled out by appinfo or Store type,
    # not by a manually curated list of product names.
    return (name or "").strip().casefold() not in {"spacewar", "steamworks development"}


def steam_local_owned_appids(steam_dir: Path, steamid64: str):
    """Resolve AppIDs backed by the active account's local Steam licences.

    The Library artwork/cache is *not* an ownership database; stale/test apps can
    remain there.  The active account's Licenses + packageinfo mapping are the
    local ownership signal.  App tickets are direct per-AppID ownership signals.
    """
    package_ids, ticket_ids, _app_nodes = steam_account_license_state(steam_dir, steamid64)
    owned = set(ticket_ids)
    if package_ids:
        try:
            package_map = steam_package_index(steam_dir)
            for package_id in package_ids:
                owned.update(package_map.get(package_id, set()))
        except Exception:
            log("Steam packageinfo ownership parse failed:\n" + traceback.format_exc())
    owned.difference_update(STEAM_NON_LIBRARY_GAME_APPIDS)
    return owned


def steam_local_library(steam_dir: Path, installed: dict, steamid64: str):
    """Get account-scoped candidates, NOT the global library artwork cache.

    appcache/librarycache is a shared image cache, not an ownership database.
    An arbitrary cover image, appinfo record or installed manifest can refer to
    another account, a store visit or an unowned free app.

    Licenses can describe uninstalled games with no activity. The active
    account's personal app list also retains previously played games and demos.
    Neither source requires a machine-wide install manifest or shared artwork.
    """
    if not steamid64 or not steamid64.isdigit():
        return {}, "No se pudo identificar la cuenta activa de Steam"
    licensed_ids = steam_local_owned_appids(steam_dir, steamid64)
    account_apps = steam_account_appids(steam_dir, steamid64)
    user_cache = steam_user_cache_appids(steam_dir, steamid64)
    candidates = licensed_ids | account_apps
    candidates.difference_update(STEAM_NON_LIBRARY_GAME_APPIDS)
    names = {i: (installed.get(i) or {}).get("name", "") for i in candidates}
    verified, local_count, store_count = steam_only_library_games(steam_dir, names)
    return verified, (
        f"cuenta Steam: {len(licensed_ids)} licencias, "
        f"{len(account_apps)} apps de usuario, {len(user_cache)} metadatos personales; "
        f"{len(verified)} juegos/demos confirmados (appinfo {local_count}, Store {store_count})"
    )


def scan_steam_library():
    steam_dir = find_steam_dir()
    steamid64 = steam_current_steamid64(steam_dir) if steam_dir else ""
    installed = steam_installed_games(steam_dir) if steam_dir else {}
    if not steam_dir:
        return [], "Abre Steam e inicia sesión para detectar tu biblioteca."

    local_names, local_msg = steam_local_library(steam_dir, installed, steamid64)
    # appcache/librarycache is shared across accounts and retains Store visits.
    # Old cache folders can outlive a license or come from another account.
    # Only folders first created during the current signed-in session are new
    # candidates; appinfo must still classify them as games/demos.
    client_games = {}
    if steamid64:
        recent_ids = steam_new_library_appids(steam_dir)
        if recent_ids:
            client_games, _, _ = steam_only_library_games(
                steam_dir, {appid: (installed.get(appid) or {}).get("name", "")
                            for appid in recent_ids})
    account_cache_ids = steam_user_cache_appids(steam_dir, steamid64)
    hidden = steam_hidden_appids(steam_dir, steamid64)
    profile_names, profile_msg = steam_profile_library(steamid64)
    last_played = steam_account_last_played(steam_dir, steamid64)
    local_playtime = steam_account_playtime_minutes(steam_dir, steamid64)
    source_notes = [local_msg, profile_msg]
    if profile_names:
        profile_games, _, _ = steam_only_library_games(steam_dir, profile_names)
        games_by_id = {**profile_games, **client_games}
        steam_save_current_snapshot(steamid64, games_by_id)
    else:
        previous = steam_load_current_snapshot(steamid64)
        removed = steam_load_snapshot_removed(steamid64)
        # A saved public list can go stale while Steam's account-specific
        # license/app records gain new games. Merge only those records; keep
        # explicit online removals out of the offline fallback.
        games_by_id = {**previous, **{appid: name for appid, name in local_names.items()
                                    if appid not in removed}, **client_games}
        if client_games:
            steam_save_current_snapshot(steamid64, games_by_id)
        source_notes.append("última biblioteca pública disponible" if previous else
                            "datos de la cuenta local; títulos de la biblioteca y del historial")

    # Apply this in both paths. A saved public snapshot must not hide demos
    # added to Steam since the last successful network sync.
    # A machine-wide install manifest can belong to a different Steam account.
    games_by_id.update(steam_local_missing_demos(
        steam_dir, local_names, games_by_id, account_cache_ids))
    # Hidden apps are omitted from the normal Library even if still licensed.
    games_by_id = {appid: name for appid, name in games_by_id.items() if appid not in hidden}
    unresolved = {appid for appid, name in games_by_id.items() if not name}
    if unresolved:
        games_by_id.update(steam_store_app_names(unresolved))

    games = []
    for appid, name in games_by_id.items():
        if not name or not _steam_library_game_allowed(appid, name):
            continue
        games.append({
            "key": f"steam:{appid}", "name": name, "source": "steam", "source_id": str(appid),
            "account_id": steamid64,
            "launcher_id": str(appid), "installed": appid in installed and not installed[appid].get("installing", False),
            "installing": bool((installed.get(appid) or {}).get("installing")),
            "install_progress": (installed.get(appid) or {}).get("install_progress"),
            "playtime_minutes": max(
                (value for value in (
                    getattr(profile_names, "playtime_minutes", {}).get(appid),
                    local_playtime.get(appid),
                ) if value is not None), default=None),
            "last_played": last_played.get(appid),
            "install_path": (installed.get(appid) or {}).get("path", ""),
            "file_count": 0, "total_size": 0, "part_count": 0, "min_part": None,
            "max_part": None, "latest_date": None, "categories": {},
        })
    games.sort(key=lambda x: x["name"].casefold())
    detail = "; ".join(x for x in source_notes if x)
    return games, (
        f"{len(games)} juegos/demos de la cuenta activa de Steam ({detail})"
        if games else f"No se pudieron confirmar juegos de la cuenta activa. {detail}"
    )


def _ubi_aes_gcm(key: bytes, nonce: bytes, ciphertext: bytes, tag: bytes) -> bytes:
    """Read the authenticated Ubisoft library cache with Windows CNG."""
    if os.name != "nt":
        raise RuntimeError("La caché VDAT de Ubisoft se lee en Windows.")

    from ctypes import wintypes

    bcrypt = ctypes.WinDLL("bcrypt.dll")
    BCRYPT_ALG_HANDLE = ctypes.c_void_p
    BCRYPT_KEY_HANDLE = ctypes.c_void_p

    bcrypt.BCryptOpenAlgorithmProvider.argtypes = [ctypes.POINTER(BCRYPT_ALG_HANDLE), wintypes.LPCWSTR, wintypes.LPCWSTR, wintypes.ULONG]
    bcrypt.BCryptOpenAlgorithmProvider.restype = ctypes.c_long
    bcrypt.BCryptSetProperty.argtypes = [BCRYPT_ALG_HANDLE, wintypes.LPCWSTR, ctypes.c_void_p, wintypes.ULONG, wintypes.ULONG]
    bcrypt.BCryptSetProperty.restype = ctypes.c_long
    bcrypt.BCryptGetProperty.argtypes = [BCRYPT_ALG_HANDLE, wintypes.LPCWSTR, ctypes.c_void_p, wintypes.ULONG, ctypes.POINTER(wintypes.ULONG), wintypes.ULONG]
    bcrypt.BCryptGetProperty.restype = ctypes.c_long
    bcrypt.BCryptGenerateSymmetricKey.argtypes = [BCRYPT_ALG_HANDLE, ctypes.POINTER(BCRYPT_KEY_HANDLE), ctypes.c_void_p, wintypes.ULONG, ctypes.c_void_p, wintypes.ULONG, wintypes.ULONG]
    bcrypt.BCryptGenerateSymmetricKey.restype = ctypes.c_long
    bcrypt.BCryptDecrypt.argtypes = [BCRYPT_KEY_HANDLE, ctypes.c_void_p, wintypes.ULONG, ctypes.c_void_p, ctypes.c_void_p, wintypes.ULONG, ctypes.c_void_p, wintypes.ULONG, ctypes.POINTER(wintypes.ULONG), wintypes.ULONG]
    bcrypt.BCryptDecrypt.restype = ctypes.c_long
    bcrypt.BCryptDestroyKey.argtypes = [BCRYPT_KEY_HANDLE]
    bcrypt.BCryptDestroyKey.restype = ctypes.c_long
    bcrypt.BCryptCloseAlgorithmProvider.argtypes = [BCRYPT_ALG_HANDLE, wintypes.ULONG]
    bcrypt.BCryptCloseAlgorithmProvider.restype = ctypes.c_long

    class AUTH_INFO(ctypes.Structure):
        _fields_ = [
            ("cbSize", wintypes.ULONG),
            ("dwInfoVersion", wintypes.ULONG),
            ("pbNonce", ctypes.POINTER(ctypes.c_ubyte)),
            ("cbNonce", wintypes.ULONG),
            ("pbAuthData", ctypes.POINTER(ctypes.c_ubyte)),
            ("cbAuthData", wintypes.ULONG),
            ("pbTag", ctypes.POINTER(ctypes.c_ubyte)),
            ("cbTag", wintypes.ULONG),
            ("pbMacContext", ctypes.POINTER(ctypes.c_ubyte)),
            ("cbMacContext", wintypes.ULONG),
            ("cbAAD", wintypes.ULONG),
            ("cbData", ctypes.c_ulonglong),
            ("dwFlags", wintypes.ULONG),
        ]

    def ok(status, where):
        if status != 0:
            raise OSError(f"{where} falló (NTSTATUS 0x{status & 0xffffffff:08x})")

    alg = BCRYPT_ALG_HANDLE()
    hkey = BCRYPT_KEY_HANDLE()
    key_obj = None
    try:
        ok(bcrypt.BCryptOpenAlgorithmProvider(ctypes.byref(alg), "AES", None, 0), "BCryptOpenAlgorithmProvider")
        mode = ctypes.create_unicode_buffer("ChainingModeGCM")
        ok(bcrypt.BCryptSetProperty(
            alg, "ChainingMode",
            ctypes.cast(mode, ctypes.POINTER(ctypes.c_ubyte)), ctypes.sizeof(mode), 0
        ), "BCryptSetProperty")

        obj_len = wintypes.ULONG()
        got = wintypes.ULONG()
        ok(bcrypt.BCryptGetProperty(
            alg, "ObjectLength", ctypes.byref(obj_len), ctypes.sizeof(obj_len), ctypes.byref(got), 0
        ), "BCryptGetProperty")
        key_obj = (ctypes.c_ubyte * max(int(obj_len.value), 1))()
        key_buf = (ctypes.c_ubyte * len(key)).from_buffer_copy(key)
        ok(bcrypt.BCryptGenerateSymmetricKey(
            alg, ctypes.byref(hkey), key_obj, len(key_obj), key_buf, len(key), 0
        ), "BCryptGenerateSymmetricKey")

        nonce_buf = (ctypes.c_ubyte * len(nonce)).from_buffer_copy(nonce)
        tag_buf = (ctypes.c_ubyte * len(tag)).from_buffer_copy(tag)
        info = AUTH_INFO()
        info.cbSize = ctypes.sizeof(AUTH_INFO)
        info.dwInfoVersion = 1
        info.pbNonce = ctypes.cast(nonce_buf, ctypes.POINTER(ctypes.c_ubyte))
        info.cbNonce = len(nonce)
        info.pbTag = ctypes.cast(tag_buf, ctypes.POINTER(ctypes.c_ubyte))
        info.cbTag = len(tag)
        info.pbMacContext = None
        info.cbMacContext = 0
        info.cbAAD = 0
        info.cbData = 0
        info.dwFlags = 0

        in_buf = (ctypes.c_ubyte * len(ciphertext)).from_buffer_copy(ciphertext)
        out_buf = (ctypes.c_ubyte * max(len(ciphertext), 1))()
        out_len = wintypes.ULONG()
        ok(bcrypt.BCryptDecrypt(
            hkey, in_buf, len(ciphertext), ctypes.byref(info), None, 0,
            out_buf, len(out_buf), ctypes.byref(out_len), 0
        ), "BCryptDecrypt")
        return bytes(out_buf[:out_len.value])
    finally:
        if hkey:
            try:
                bcrypt.BCryptDestroyKey(hkey)
            except Exception:
                pass
        if alg:
            try:
                bcrypt.BCryptCloseAlgorithmProvider(alg, 0)
            except Exception:
                pass


def _ubi_fields(data):
    """Yield protobuf field numbers and scalar values from a cache message."""
    position = 0

    def varint():
        nonlocal position
        value = 0
        for shift in range(0, 64, 7):
            if position >= len(data):
                break
            byte = data[position]
            position += 1
            value |= (byte & 127) << shift
            if byte < 128:
                return value
        raise ValueError("Campo VDAT truncado")

    while position < len(data):
        tag = varint()
        number, wire_type = divmod(tag, 8)
        if not number:
            raise ValueError("Campo VDAT inválido")
        if wire_type == 0:
            yield number, varint()
            continue
        if wire_type == 2:
            length = varint()
        elif wire_type in (1, 5):
            length = 8 if wire_type == 1 else 4
        else:
            raise ValueError("Tipo de campo VDAT desconocido")
        end = position + length
        if end > len(data):
            raise ValueError("Registro VDAT truncado")
        if wire_type == 2:
            yield number, data[position:end]
        position = end


def _ubi_vdat_library_bytes(path):
    """Read only Ubisoft game configuration or ownership databases."""
    is_catalog = path.parent.name == "configuration" and path.name == "configurations.vdat"
    is_ownership = path.parent.name == "ownership" and re.fullmatch(
        r"[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}\.vdat", path.name, re.I
    )
    if not (is_catalog or is_ownership) or path.stat().st_size > 32 * 1024 * 1024:
        raise ValueError("Archivo de biblioteca VDAT no válido")
    envelope = dict(_ubi_fields(dict(_ubi_fields(path.read_bytes()))[1]))
    header = dict(_ubi_fields(envelope[1]))
    fields = dict(_ubi_fields(header[2]))
    key_id, nonce, tag = fields[2], fields[3], fields[4]
    if (header[1] != 1 or fields[1] != 1 or not re.fullmatch(rb"[a-f0-9]{32}", key_id, re.I)
            or len(nonce) != 12 or len(tag) != 16):
        raise ValueError("Formato de biblioteca VDAT no reconocido")
    local = Path(os.environ["LOCALAPPDATA"])
    key_path = local / "Ubisoft Game Launcher" / "store" / (key_id.decode("ascii") + ".bin")
    if key_path.stat().st_size > 4096:
        raise ValueError("Protección de caché VDAT inesperada")
    key = dpapi_unprotect(key_path.read_bytes())
    if len(key) != 32:
        raise ValueError("Protección de caché VDAT inválida")
    return _ubi_aes_gcm(key, nonce, envelope[2], tag)


def _ubi_convert_data(value):
    if value > 256 * 256:
        value -= (128 * 256 * ((value + (256 * 256) - 1) // (256 * 256)))
        value -= (128 * ((value + 255) // 256))
    elif value > 256:
        value -= (128 * ((value + 255) // 256))
    return value


def _ubi_config_header(header: bytes, second_eight=False):
    try:
        offset, multiplier, record_size, tmp_size = 1, 1, 0, 0
        if second_eight:
            while header[offset] != 0x08 or (header[offset] == 0x08 and header[offset + 1] == 0x08):
                record_size += header[offset] * multiplier; multiplier *= 256; offset += 1; tmp_size += 1
        else:
            while header[offset] != 0x08 or record_size == 0:
                record_size += header[offset] * multiplier; multiplier *= 256; offset += 1; tmp_size += 1
        record_size = _ubi_convert_data(record_size)
        offset += 1
        multiplier, install_id = 1, 0
        while header[offset] != 0x10 or header[offset + 1] == 0x10:
            install_id += header[offset] * multiplier; multiplier *= 256; offset += 1
        install_id = _ubi_convert_data(install_id)
        offset += 1
        multiplier, launch_id = 1, 0
        while header[offset] != 0x1A or (header[offset] == 0x1A and header[offset + 1] == 0x1A):
            launch_id += header[offset] * multiplier; multiplier *= 256; offset += 1
        launch_id = _ubi_convert_data(launch_id)
        if record_size - offset < 128 <= record_size:
            tmp_size -= 1; record_size += 1
        return record_size - offset, install_id, launch_id, offset + tmp_size + 1
    except Exception:
        return 0, 0, 0, 10


def _ubi_ownership_header(header: bytes):
    try:
        offset, multiplier, record_size, tmp_size = 1, 1, 0, 0
        if header[offset - 1] != 0x0A:
            return None, None, None
        while header[offset] != 0x08 or record_size == 0:
            record_size += header[offset] * multiplier; multiplier *= 256; offset += 1; tmp_size += 1
        record_size = _ubi_convert_data(record_size)
        offset += 1
        multiplier, launch_id = 1, 0
        while header[offset] != 0x10 or header[offset + 1] == 0x10:
            launch_id += header[offset] * multiplier; multiplier *= 256; offset += 1
        launch_id = _ubi_convert_data(launch_id)
        offset += 1
        multiplier, launch2 = 1, 0
        while header[offset] != 0x22:
            launch2 += header[offset] * multiplier; multiplier *= 256; offset += 1
        launch2 = _ubi_convert_data(launch2)
        return launch_id, launch2, record_size + tmp_size + 1
    except Exception:
        return None, None, None


def _extract_ubi_title(text):
    """Pick the actual game's title, not a nested helper/stub label.

    Ubisoft configurations contain YAML. The full PyYAML package is deliberately
    absent from the portable runtime, so read simple scalar keys and their
    indentation. This also preserves apostrophes in titles (Assassin's Creed).
    """
    rows = []
    for raw in text.replace("\\t", "    ").splitlines():
        m = re.match(r"^(\s*)(name|game_identifier|GAMENAME)\s*:\s*(.*?)\s*$", raw, re.I)
        if not m:
            continue
        key = m.group(2).lower()
        value = m.group(3).split(" #", 1)[0].strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in ('"', "'"):
            value = value[1:-1].strip()
            if raw.strip().startswith('name: "'):
                value = value.replace(r'\"', '"')
            if raw.strip().startswith("name: '"):
                value = value.replace("''", "'")
        if value and normalize_text(value) not in {"gamename", "l1", "ubisoft game", "name", "none", "null", "unknown"}:
            rows.append((key, len(m.group(1).expandtabs(4)), value))
    # Prefer `root: name:` (usually two-space indentation) to arbitrary
    # nested name keys from platform/installer sections.
    names = [(depth, value) for key, depth, value in rows if key == "name"]
    if names:
        return min(names, key=lambda item: item[0])[1]
    for key in ("game_identifier", "gamename"):
        for actual, _, value in rows:
            if actual == key:
                return value
    return ""


def parse_ubisoft_configs(path: Path):
    """Decode Ubisoft's binary records (including alternate length delimiters).

    Some launcher versions write a doubled 0x08 in the length header. The
    original scanner skipped the entire next record when this happens, losing
    owned games. The two-mode header recovery follows the launcher format.
    """
    if path.suffix.casefold() == ".vdat":
        records = []
        for field, payload in _ubi_fields(_ubi_vdat_library_bytes(path)):
            if field != 1 or not isinstance(payload, bytes):
                continue
            row = dict(_ubi_fields(payload))
            install_id, launch_id = row.get(2, 0), row.get(1, 0)
            yaml = row.get(3, b"").decode("utf-8", errors="replace")
            if (not re.search(r"(?m)^\s*start_game\s*:", yaml)
                    or re.search(r"(?mi)^\s*is_ulc\s*:\s*(?:true|yes|1)\b", yaml)
                    or re.search(r"(?mi)^\s*third_party_platform\s*:", yaml)):
                continue
            name = _extract_ubi_title(yaml)
            if name and launch_id:
                records.append({"install_id": install_id or launch_id, "launch_id": launch_id, "name": name})
        return records
    data = path.read_bytes()
    records = []
    pos, seen = 0, set()
    end = len(data)
    while pos + 10 <= end:
        if data[pos] != 0x0A:
            # Resynchronise on the next protobuf record boundary, bounded by
            # the length of the current file; never treat arbitrary bytes as IDs.
            nxt = data.find(b'\x0a', pos + 1)
            if nxt < 0:
                break
            pos = nxt
            continue
        chunk = data[pos:pos + 96]
        attempts = []
        for second in (False, True):
            size, iid, lid, header = _ubi_config_header(chunk, second_eight=second)
            body_start, body_end = pos + header, pos + header + size
            if (size < 64 or size > 16 * 1024 * 1024 or
                    header < 6 or header > 80 or body_end > end or body_end <= pos):
                continue
            next_boundary = body_end == end or data[body_end] == 0x0A
            attempts.append((next_boundary, second, size, iid, lid, header, body_start, body_end))
        if not attempts:
            pos += 1
            continue
        # Strongly prefer an exact next-record boundary; this avoids accepting
        # an incorrect first header and stepping over the following game.
        attempts.sort(key=lambda x: (x[0], not x[1]), reverse=True)
        aligned, _, size, install_id, launch_id, header_size, body_start, body_end = attempts[0]
        if not aligned:
            pos += 1
            continue
        body = data[body_start:body_end]
        if b'start_game' in body:
            text = body.decode('utf-8', errors='replace')
            title = _extract_ubi_title(text)
            if title:
                install_id = int(install_id or 0)
                launch_id = int(launch_id or install_id or 0)
                if install_id or launch_id:
                    key = (install_id, launch_id, normalize_text(title))
                    if key not in seen:
                        records.append({'install_id': install_id, 'launch_id': launch_id, 'name': title})
                        seen.add(key)
        pos = body_end
    return records

def parse_ubisoft_ownership(path: Path):
    if path.suffix.casefold() == ".vdat":
        ids = set()
        for field, payload in _ubi_fields(_ubi_vdat_library_bytes(path)):
            if field != 1 or not isinstance(payload, bytes):
                continue
            row = dict(_ubi_fields(payload))
            ids.update(value for value in (row.get(1), row.get(2))
                       if isinstance(value, int) and value > 0)
        return ids
    data = path.read_bytes()
    ids = set()
    pos = 0x108
    while pos < len(data):
        a, b, size = _ubi_ownership_header(data[pos:])
        if not a or not b or not size:
            break
        ids.add(int(a)); ids.add(int(b)); pos += size
    return ids


def find_ubisoft_caches():
    """Discover all actual Ubisoft Connect cache roots (user + installation).

    Since 2026 Ubisoft has used both the per-user and the install-directory
    locations. A folder containing only http2/LevelDB is *not* sufficient to
    infer which folder contains the game configuration and ownership data.
    Never return early after finding a web cache.
    """
    local = Path(os.getenv("LOCALAPPDATA") or (Path.home() / "AppData" / "Local")) / "Ubisoft Game Launcher"
    candidates = [local / "cache"]

    if winreg is not None:
        views = [0]
        for flag in (getattr(winreg, "KEY_WOW64_32KEY", 0), getattr(winreg, "KEY_WOW64_64KEY", 0)):
            if flag and flag not in views:
                views.append(flag)
        for hive in (winreg.HKEY_LOCAL_MACHINE, winreg.HKEY_CURRENT_USER):
            for keyname in (r"SOFTWARE\Ubisoft\Launcher", r"SOFTWARE\WOW6432Node\Ubisoft\Launcher"):
                for view in views:
                    try:
                        with winreg.OpenKey(hive, keyname, 0, winreg.KEY_READ | view) as key:
                            for value_name in ("InstallDir", "InstallLocation"):
                                try:
                                    install, _ = winreg.QueryValueEx(key, value_name)
                                    if install:
                                        path = Path(os.path.expandvars(str(install).strip('"')))
                                        if path.suffix.lower() == ".exe":
                                            path = path.parent
                                        candidates.append(path / "cache")
                                except OSError:
                                    pass
                    except OSError:
                        pass

    # Registry entries may be absent or broken after upgrades or custom installs.
    # Check default folders too, without scanning entire disks.
    for env_name in ("ProgramFiles(x86)", "ProgramFiles", "ProgramW6432"):
        base = os.getenv(env_name)
        if base:
            candidates.append(Path(base) / "Ubisoft" / "Ubisoft Game Launcher" / "cache")

    found = []
    seen = set()
    for cache in candidates:
        try:
            norm = os.path.normcase(str(cache.resolve(strict=False))).casefold()
        except OSError:
            norm = str(cache).casefold()
        if norm in seen:
            continue
        seen.add(norm)
        if not cache.is_dir():
            continue
        if _ubisoft_config_file(cache).is_file() or (cache / "ownership").is_dir() or (cache / "http2").is_dir() or (cache / "Local Storage").is_dir() or (cache / "webcache").is_dir():
            found.append(cache)
    return found


def _ubisoft_cache_strength(cache: Path):
    """Prefer actual game-library data over web-only cache files."""
    points = 0
    if _ubisoft_config_file(cache).is_file():
        points += 2
    try:
        if any(p.is_file() for p in (cache / "ownership").iterdir()):
            points += 4
    except OSError:
        pass
    return points


def find_ubisoft_cache():
    """Return the most useful cache, for compatibility with existing callers."""
    caches = find_ubisoft_caches()
    return max(caches, key=_ubisoft_cache_strength) if caches else None


def _ubisoft_config_file(cache):
    directory = cache / "configuration"
    vdat = directory / "configurations.vdat"
    return vdat if vdat.is_file() else directory / "configurations"


def ubisoft_installed_games():
    installed = {}
    if winreg is None:
        return installed
    roots = [
        (winreg.HKEY_LOCAL_MACHINE, r"SOFTWARE\Ubisoft\Launcher\Installs"),
        (winreg.HKEY_LOCAL_MACHINE, r"SOFTWARE\WOW6432Node\Ubisoft\Launcher\Installs"),
    ]
    for hive, keyname in roots:
        try:
            with winreg.OpenKey(hive, keyname) as root:
                i = 0
                while True:
                    try:
                        sub = winreg.EnumKey(root, i); i += 1
                    except OSError:
                        break
                    if not sub.isdigit():
                        continue
                    path = ""
                    try:
                        with winreg.OpenKey(root, sub) as key:
                            for value_name in ("InstallDir", "InstallLocation"):
                                try:
                                    value, _ = winreg.QueryValueEx(key, value_name)
                                    if value:
                                        path = str(value)
                                        break
                                except OSError:
                                    pass
                    except OSError:
                        pass
                    installed[int(sub)] = path
        except OSError:
            pass
    return installed


def ubisoft_has_game_executable(path):
    """Registry entries can appear before an installation has downloaded files."""
    root = Path(path) if path else None
    if not root or not root.is_dir():
        return False
    ignored_dirs = {"__redist", "_commonredist", "_redist", "redist", "support", "installers", "easyanticheat", "battleye", "support_files", "uplay_download", ".uplay", ".installer", "download", "downloads"}
    ignored_names = ("setup", "uninstall", "unins", "crash", "unitycrash", "dxsetup", "vcredist", "uplay", "upc", "ubisoftconnect", "easyanticheat", "beservice")
    visited = 0
    try:
        for current, dirs, files in os.walk(root):
            relative = Path(current).relative_to(root)
            if len(relative.parts) >= 3:
                dirs[:] = []
            else:
                dirs[:] = [d for d in dirs if d.casefold() not in ignored_dirs]
            visited += len(files)
            if visited > 10000:
                return False
            for name in files:
                stem = Path(name).stem.casefold()
                if name.casefold().endswith('.exe') and not stem.startswith(ignored_names):
                    return True
    except OSError:
        return False
    return False



def ubisoft_game_uninstall_command(game_id: str):
    """Return Ubisoft's registered per-game uninstaller command, if present.

    Installed Ubisoft titles normally register an entry named
    ``Uplay Install <id>`` under Windows' Uninstall registry. Launching that
    command goes straight to the title's own uninstall flow instead of merely
    opening Ubisoft Connect's general library.
    """
    if winreg is None:
        return ""
    try:
        gid = str(int(str(game_id).strip()))
    except (TypeError, ValueError):
        return ""

    subkeys = [
        rf"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Uplay Install {gid}",
        rf"SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Uplay Install {gid}",
    ]
    views = [0]
    for flag_name in ("KEY_WOW64_32KEY", "KEY_WOW64_64KEY"):
        flag = getattr(winreg, flag_name, 0)
        if flag and flag not in views:
            views.append(flag)

    for subkey in subkeys:
        for view in views:
            try:
                with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, subkey, 0, winreg.KEY_READ | view) as key:
                    # Prefer the interactive uninstaller, not QuietUninstallString,
                    # because the user explicitly wants the confirmation menu.
                    value, _ = winreg.QueryValueEx(key, "UninstallString")
                    value = str(value or "").strip()
                    if value:
                        return value
            except OSError:
                continue
    return ""


def shell_execute_command_line(command: str):
    """Execute a Windows registered command line without routing through cmd.exe."""
    if os.name != "nt":
        raise RuntimeError("Esta función requiere Windows.")
    command = str(command or "").strip()
    if not command:
        raise RuntimeError("Windows no proporcionó un comando de desinstalación.")

    argc = ctypes.c_int(0)
    shell32 = ctypes.windll.shell32
    kernel32 = ctypes.windll.kernel32
    shell32.CommandLineToArgvW.argtypes = [ctypes.c_wchar_p, ctypes.POINTER(ctypes.c_int)]
    shell32.CommandLineToArgvW.restype = ctypes.POINTER(ctypes.c_wchar_p)
    argv_ptr = shell32.CommandLineToArgvW(command, ctypes.byref(argc))
    if not argv_ptr or argc.value < 1:
        raise RuntimeError("No se pudo interpretar el comando de desinstalación.")
    try:
        argv = [argv_ptr[i] for i in range(argc.value)]
    finally:
        kernel32.LocalFree.argtypes = [ctypes.c_void_p]
        kernel32.LocalFree.restype = ctypes.c_void_p
        kernel32.LocalFree(ctypes.cast(argv_ptr, ctypes.c_void_p))

    exe = argv[0]
    params = subprocess.list2cmdline(argv[1:]) if len(argv) > 1 else None
    shell32.ShellExecuteW.argtypes = [ctypes.c_void_p, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_int]
    shell32.ShellExecuteW.restype = ctypes.c_void_p
    result = shell32.ShellExecuteW(None, "open", exe, params, None, 1)
    code = int(result or 0)
    if code <= 32:
        raise RuntimeError(f"Windows no pudo abrir el desinstalador (código {code}).")


def registered_game_uninstaller(game):
    """Find one unambiguous per-game Windows uninstaller, never a launcher entry."""
    if winreg is None:
        return ""
    name = normalize_text(str(game.get("name") or ""))
    path = str(game.get("install_path") or "").strip().strip('"')
    target_path = os.path.normcase(os.path.normpath(os.path.expandvars(path))) if path else ""
    if not name:
        return ""
    matches = set()
    roots = (
        (winreg.HKEY_LOCAL_MACHINE, r"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall"),
        (winreg.HKEY_LOCAL_MACHINE, r"SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall"),
        (winreg.HKEY_CURRENT_USER, r"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall"),
    )
    views = {0, getattr(winreg, "KEY_WOW64_32KEY", 0), getattr(winreg, "KEY_WOW64_64KEY", 0)}
    for hive, root in roots:
        for view in views:
            try:
                parent = winreg.OpenKey(hive, root, 0, winreg.KEY_READ | view)
            except OSError:
                continue
            with parent:
                for index in range(6000):
                    try:
                        subkey = winreg.EnumKey(parent, index)
                    except OSError:
                        break
                    try:
                        entry = winreg.OpenKey(parent, subkey, 0, winreg.KEY_READ | view)
                    except OSError:
                        continue
                    with entry:
                        def value(key):
                            try:
                                raw, _ = winreg.QueryValueEx(entry, key)
                                return raw.strip() if isinstance(raw, str) else ""
                            except OSError:
                                return ""
                        display = value("DisplayName")
                        if normalize_text(display) != name:
                            continue
                        location = value("InstallLocation").strip('"')
                        if target_path and location and os.path.normcase(os.path.normpath(os.path.expandvars(location))) != target_path:
                            continue
                        command = value("UninstallString")
                        if command:
                            matches.add(command)
    return next(iter(matches)) if len(matches) == 1 else ""

def ubisoft_installed_registry_titles():
    """Get names for actually registered Ubisoft titles without an ID/name list.

    If the binary configuration index is missing, an installed game can still
    be identified through Windows' per-game 'Uplay Install <id>' uninstall key.
    """
    result = {}
    if winreg is None:
        return result
    suffix = r"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall"
    views = [0]
    for name in ('KEY_WOW64_32KEY', 'KEY_WOW64_64KEY'):
        flag = getattr(winreg, name, 0)
        if flag and flag not in views:
            views.append(flag)
    for hive in (winreg.HKEY_LOCAL_MACHINE, winreg.HKEY_CURRENT_USER):
        for view in views:
            try:
                with winreg.OpenKey(hive, suffix, 0, winreg.KEY_READ | view) as root:
                    i = 0
                    while True:
                        try:
                            sub = winreg.EnumKey(root, i); i += 1
                        except OSError:
                            break
                        m = re.fullmatch(r"Uplay Install (\d+)", sub, re.I)
                        if not m:
                            continue
                        try:
                            with winreg.OpenKey(root, sub) as key:
                                title = str(winreg.QueryValueEx(key, 'DisplayName')[0] or '').strip()
                                path = ''
                                try:
                                    path = str(winreg.QueryValueEx(key, 'InstallLocation')[0] or '').strip()
                                except OSError:
                                    pass
                                if title and normalize_text(title) not in {'ubisoft connect', 'uplay'}:
                                    result[int(m.group(1))] = (title, path)
                        except OSError:
                            pass
            except OSError:
                pass
    return result


def write_ubisoft_diagnostic(report):
    """Write counts only: no paths, account identifiers, credentials or games."""
    try:
        fields = ('cache_roots', 'configuration_files', 'configuration_records',
                  'ownership_files', 'ownership_records', 'registered_installs',
              'named_installs', 'confirmed_games', 'reason')
        lines = [f'TelegramVault {APP_VERSION} - Diagnostico Ubisoft',
                 'El informe no contiene datos de acceso, nombres, IDs ni rutas.']
        lines += [f'{key}: {report.get(key, "?")}' for key in fields]
        target = APP_DIR / 'ubisoft_diagnostico.txt'
        tmp = target.with_suffix('.tmp')
        tmp.write_text('\n'.join(lines) + '\n', encoding='utf-8')
        os.replace(tmp, target)
    except Exception:
        log('No se pudo guardar el diagnostico de Ubisoft: ' + traceback.format_exc())


def scan_ubisoft_library():
    """Read the active Ubisoft library across both cache locations.

    Configuration only describes titles and does not prove they belong to the
    account. An ownership record, online entitlement or installed registry
    entry must back each local title before it reaches the UI.
    """
    caches = find_ubisoft_caches()
    report = {'cache_roots': len(caches), 'configuration_files': 0,
              'configuration_records': 0, 'ownership_files': 0,
              'ownership_records': 0, 'registered_installs': 0,
              'named_installs': 0, 'confirmed_games': 0,
              'reason': 'sin datos'}
    # The Ubisoft installation registry is still useful when the cache was
    # moved, cleared, or has never been populated. Do not return yet: installed
    # games with a proper per-game uninstall entry can still be detected.
    records = []
    for cache in caches:
        cfg = _ubisoft_config_file(cache)
        if not cfg.is_file():
            continue
        try:
            found = parse_ubisoft_configs(cfg)
            records.extend(found)
            report['configuration_files'] += 1
            report['configuration_records'] += len(found)
        except Exception:
            log("Ubisoft configuration parse failed:\n" + traceback.format_exc())

    # Select one profile (rather than merging multiple user accounts).
    # Read across both caches, because they may each have a copy of the same
    # profile's ownership file from a different update time.
    ownership_files = []
    for cache in caches:
        directory = cache / "ownership"
        try:
            ownership_files.extend(p for p in directory.iterdir() if p.is_file())
        except OSError:
            pass
    def modified(path):
        try:
            return path.stat().st_mtime_ns
        except OSError:
            return 0
    ownership_files.sort(key=modified, reverse=True)
    report['ownership_files'] = len(ownership_files)
    owned = set()
    for file in ownership_files:
        try:
            parsed = parse_ubisoft_ownership(file)
            if parsed:
                owned = set(parsed)
                break
        except Exception:
            continue
    report['ownership_records'] = len(owned)

    installed = ubisoft_installed_games()
    registry_titles = ubisoft_installed_registry_titles()
    report['registered_installs'] = len(installed)
    report['named_installs'] = len(registry_titles)

    candidates = []
    for rec in records:
        iid = int(rec.get("install_id") or 0)
        lid = int(rec.get("launch_id") or iid or 0)
        name = str(rec.get("name") or "").strip()
        if not name or not (iid or lid):
            continue
        is_registered = iid in installed or lid in installed
        install_path = installed.get(iid, "") or installed.get(lid, "") or ""
        is_installed = is_registered and ubisoft_has_game_executable(install_path)
        is_owned = iid in owned or lid in owned
        if not (is_owned or is_registered):
            continue
        state_id = iid if iid in installed else (lid if lid in installed else (iid or lid))
        launch_id = lid or iid or state_id
        candidates.append({
            "name": name,
            "source_id": str(state_id),
            "launcher_id": str(launch_id),
            "installed": bool(is_installed),
            "installing": bool(is_registered and not is_installed),
            "install_path": installed.get(iid, "") or installed.get(lid, "") or "",
            "rank": (2 if is_owned else 1, 2 if is_installed else 0),
        })

    # Registered per-game uninstall entries are a second independent source
    # of names for games already installed on this computer.
    for gid, (title, reg_path) in registry_titles.items():
        if gid not in installed and not reg_path:
            continue
        candidates.append({
            'name': title, 'source_id': str(gid), 'launcher_id': str(gid),
            'installed': ubisoft_has_game_executable(installed.get(gid) or reg_path),
            'installing': not ubisoft_has_game_executable(installed.get(gid) or reg_path), 'install_path': installed.get(gid) or reg_path,
            'rank': (1, 2),
        })

    best = {}
    for row in candidates:
        norm = normalize_text(row["name"])
        if not norm:
            continue
        prev = best.get(norm)
        if prev is None or row["rank"] > prev["rank"]:
            best[norm] = row

    games = []
    for row in sorted(best.values(), key=lambda r: r["name"].casefold()):
        games.append({
            "key": f"ubisoft:{row['source_id']}",
            "name": row["name"],
            "source": "ubisoft",
            "source_id": row["source_id"],
            "launcher_id": row["launcher_id"],
            "installed": row["installed"],
            "installing": row.get("installing", False),
            "install_path": row["install_path"],
            "file_count": 0, "total_size": 0, "part_count": 0, "min_part": None,
            "max_part": None, "latest_date": None, "categories": {},
        })

    report['confirmed_games'] = len(games)
    if games:
        report['reason'] = 'datos locales verificados'
        write_ubisoft_diagnostic(report)
        return games, f"{len(games)} juegos detectados en {len(caches)} ubicaciones de Ubisoft · licencias e instalaciones locales"
    if not records:
        report['reason'] = 'no se pudieron leer nombres desde configurations'
        write_ubisoft_diagnostic(report)
        return [], "Ubisoft: no se encontraron títulos en configurations. Abre Biblioteca en Ubisoft Connect."
    if not owned and not installed:
        report['reason'] = 'sin licencias locales ni juegos instalados registrados'
        write_ubisoft_diagnostic(report)
        return [], "Ubisoft: hay nombres, pero faltan las licencias de la cuenta. Consulta el diagnóstico."
    report['reason'] = 'los identificadores de licencia no coinciden con las configuraciones'
    write_ubisoft_diagnostic(report)
    return [], "Ubisoft: no coinciden las licencias con los juegos. Consulta el diagnóstico."


def epic_basic_auth():
    token = base64.b64encode(f"{EPIC_CLIENT_ID}:{EPIC_CLIENT_SECRET}".encode()).decode()
    return "basic " + token


def epic_request_token(params):
    return http_json(
        EPIC_OAUTH_URL, method="POST", data=params,
        headers={"Authorization": epic_basic_auth(), "Content-Type": "application/x-www-form-urlencoded"},
        timeout=30,
    )


class EpicSessionExpired(RuntimeError):
    """Epic rejected the stored login; only the user can fix it."""


def _epic_is_transient(exc):
    """Connection cuts and busy servers say nothing about the user's login."""
    if isinstance(exc, urllib.error.HTTPError):
        return exc.code in {408, 425, 429} or exc.code >= 500
    return isinstance(exc, (urllib.error.URLError, TimeoutError, ConnectionError, ssl.SSLError,
                            http.client.HTTPException))


def epic_retry(call, *, attempts=3, sleep=time.sleep):
    for attempt in range(attempts):
        try:
            return call()
        except Exception as exc:
            if attempt + 1 >= attempts or not _epic_is_transient(exc):
                raise
            sleep(0.6 * (attempt + 1) ** 2)


_EPIC_TOKEN_LOCK = threading.Lock()
_EPIC_TOKEN = {}


def epic_forget_access_token():
    with _EPIC_TOKEN_LOCK:
        _EPIC_TOKEN.clear()


def epic_login_with_refresh():
    """Reuse the access token until shortly before it expires.

    Epic rotates the refresh token on every use. Renewing it for each automatic
    sync made any dropped connection able to break the stored login.
    """
    session = load_epic_session()
    refresh = session.get("refresh_token")
    if not refresh:
        raise RuntimeError("Epic no está conectado")
    with _EPIC_TOKEN_LOCK:
        if _EPIC_TOKEN.get("refresh") == refresh and time.monotonic() < _EPIC_TOKEN.get("until", 0):
            return _EPIC_TOKEN["access"]
        try:
            data = epic_retry(lambda: epic_request_token({"grant_type": "refresh_token", "refresh_token": refresh}))
        except urllib.error.HTTPError as exc:
            if exc.code in {400, 401, 403}:
                raise EpicSessionExpired("la sesión ha caducado") from exc
            raise
        if not data.get("access_token"):
            raise RuntimeError("Epic no devolvió un access token")
        current = data.get("refresh_token") or refresh
        save_epic_session({"refresh_token": current, "account_id": data.get("account_id") or session.get("account_id")})
        try:
            lifetime = float(data.get("expires_in") or 0)
        except (TypeError, ValueError):
            lifetime = 0
        _EPIC_TOKEN.update(refresh=current, access=data["access_token"],
                           until=time.monotonic() + max(0, lifetime - 300))
        return data["access_token"]


def epic_playtime_seconds(access_token, account_id, *, cache_path=None, fetch=None, now=None):
    """Best-effort Epic history from the account the user connected explicitly.

    The launcher service is undocumented. Preserve the last confirmed totals
    through offline periods and authentication failures; never infer zero for
    an artifact omitted by the response.
    """
    cache_path = cache_path or EPIC_PLAYTIME_PATH
    now = time.time() if now is None else now
    try:
        cached = json.loads(cache_path.read_text(encoding="utf-8"))
        if not isinstance(cached, dict) or cached.get("account_id") != account_id:
            cached = {}
    except (OSError, ValueError):
        cached = {}
    totals = cached.get("seconds") or {}
    if not isinstance(totals, dict):
        totals = {}
    totals = {str(k).casefold(): v for k, v in totals.items()
              if isinstance(v, int) and not isinstance(v, bool) and 0 <= v <= 360000000}
    fetched = cached.get("fetched")
    if not access_token or not account_id or (isinstance(fetched, (int, float)) and 0 <= now - fetched < 900):
        return totals
    fetch = fetch or http_json
    url = f"https://library-service.live.use1a.on.epicgames.com/library/api/public/playtime/account/{quote(account_id, safe='')}/all"
    try:
        records = fetch(url, headers={"Authorization": f"bearer {access_token}"}, timeout=15)
        if not isinstance(records, list):
            return totals
        for item in records:
            if not isinstance(item, dict):
                continue
            artifact = str(item.get("artifactId") or "").strip().casefold()
            seconds = item.get("totalTime")
            if artifact and isinstance(seconds, (int, float)) and not isinstance(seconds, bool) and 0 <= seconds <= 360000000:
                totals[artifact] = max(totals.get(artifact, 0), int(seconds))
        data = {"account_id": account_id, "fetched": now, "seconds": totals}
        cache_path.parent.mkdir(parents=True, exist_ok=True)
        temporary = cache_path.with_suffix(".tmp")
        temporary.write_text(json.dumps(data), encoding="utf-8")
        os.replace(temporary, cache_path)
    except Exception as exc:
        status = getattr(exc, "code", None)
        log(f"Epic playtime unavailable ({type(exc).__name__}{' HTTP ' + str(status) if status else ''}); keeping last verified totals")
    return totals


def epic_game_playtime_minutes(playtimes, app_name):
    seconds = playtimes.get(str(app_name or "").casefold())
    return seconds / 60 if seconds is not None else None


def epic_catalog_item(access_token, namespace, catalog_id):
    url = (
        f"https://{EPIC_CATALOG_HOST}/catalog/api/shared/namespace/{quote(str(namespace), safe='')}/bulk/items?"
        + urlencode({"id": str(catalog_id), "includeDLCDetails": "true", "includeMainGameDetails": "true", "country": "ES", "locale": "es-ES"})
    )
    try:
        obj = epic_retry(lambda: http_json(url, headers={"Authorization": f"bearer {access_token}"}, timeout=20))
        item = obj.get(str(catalog_id)) if isinstance(obj, dict) else None
        return item if isinstance(item, dict) else None
    except Exception:
        return None


def epic_item_is_game(item):
    """Return True for a base playable Epic title, excluding DLC/tools/components.

    Epic's metadata is not consistent enough to require a ``games`` category:
    some legitimate titles (including older/free-to-play entries) omit it.  We
    therefore exclude known non-games instead of requiring one exact category.
    """
    if not isinstance(item, dict) or not item:
        return False
    if isinstance(item.get("mainGameItem"), dict) and item.get("mainGameItem"):
        return False
    namespace = str(item.get("namespace") or "").strip().lower()
    if namespace in {"ue", "unrealengine"}:
        return False
    title = str(item.get("title") or "").strip()
    if not title:
        return False
    paths = [str(c.get("path", "")).strip().lower() for c in (item.get("categories") or []) if isinstance(c, dict)]
    exact_exclude = {"assets", "asset-format", "plugins", "projects", "mods", "engines", "software"}
    if any(p in exact_exclude for p in paths):
        return False
    if any("digitalextras" in p for p in paths):
        return False
    if any(("addons" in p or p.startswith("dlc")) and "games" not in p for p in paths):
        return False
    releases = [r for r in (item.get("releaseInfo") or []) if isinstance(r, dict)]
    if releases:
        platforms = []
        for r in releases:
            ps = r.get("platform")
            if isinstance(ps, list): platforms.extend(str(x) for x in ps)
            elif ps: platforms.append(str(ps))
        if platforms and all(p.lower() in {"android", "ios"} for p in platforms):
            return False
    low_title = normalize_text(title)
    if "unreal editor for fortnite" in low_title:
        return False
    return True


def epic_game_metadata(item):
    """Reuse public catalog artwork returned by the existing account sync."""
    if not isinstance(item, dict):
        return None
    images = [x for x in (item.get("keyImages") or []) if isinstance(x, dict)
              and str(x.get("url") or "").startswith("https://")]
    cover = next((x["url"] for x in images if str(x.get("type", "")).lower()
                  in {"offerimagelandscape", "dieselstorefrontwide", "thumbnail"}),
                 images[0]["url"] if images else "")
    portrait = next((x["url"] for wanted in ("dieselgameboxtall", "offerimagetall") for x in images
                     if str(x.get("type", "")).lower() == wanted), "")
    # Key art and landscape/featured tiles are not gameplay screenshots. Keep
    # only explicitly tagged screenshots, and don't repeat the cover in the
    # gallery. The Go metadata layer can then fill genuine screenshots from
    # verified store/catalog sources when Epic supplies none.
    screenshots = []
    seen_screenshots = set()
    for image in images:
        image_type = str(image.get("type", "")).strip().lower()
        image_url = str(image.get("url") or "").strip()
        if "screenshot" not in image_type or not image_url or image_url == cover or image_url in seen_screenshots:
            continue
        screenshots.append(image_url)
        seen_screenshots.add(image_url)
        if len(screenshots) >= 6:
            break
    title = str(item.get("title") or "")
    slug = str(item.get("productSlug") or item.get("urlSlug") or "").strip("/")
    source_url = ("https://store.epicgames.com/es-ES/p/" + quote(slug, safe="/") if slug
                  else "https://store.epicgames.com/es-ES/browse?q=" + quote(title))
    return {"title": title, "description": str(item.get("description") or item.get("shortDescription") or ""),
            "cover": cover, "portrait": portrait, "screenshots": screenshots, "source": "Epic Games", "source_url": source_url,
            "developer": str(item.get("developer") or "")}


def _epic_component_app(app_name: str, title: str = ""):
    app = str(app_name or "").strip().casefold()
    t = normalize_text(title)
    if app.startswith("fortnite_"):
        return True
    if app in {"fortnitecontent", "fortnite_studio", "fortnite_stwcontent"}:
        return True
    if "unreal editor for fortnite" in t:
        return True
    return False


def _epic_readable_title(value):
    value = str(value or "").strip()
    if not value or re.fullmatch(r"[0-9a-f]{24,64}", value, re.I):
        return ""
    if value.casefold() in {"epic games", "epicgames", "games", "game", "windows", "win64"}:
        return ""
    return value


def _epic_install_title(local):
    if not local:
        return ""
    if title := _epic_readable_title(local.get("name")):
        return title
    folder = Path(str(local.get("path") or "")).name
    if not _epic_readable_title(folder):
        return ""
    # Epic often installs to a compact CamelCase folder such as RocketLeague.
    folder = re.sub(r"(?<=[a-z])(?=[A-Z])|(?<=[A-Za-z])(?=\d)", " ", folder)
    return re.sub(r"[_-]+", " ", folder).strip()


def _epic_load_title_cache():
    try:
        data = json.loads(EPIC_TITLE_CACHE_PATH.read_text(encoding="utf-8"))
        if isinstance(data, dict):
            return {str(k): title for k, value in data.items()
                    if (title := _epic_readable_title(value))}
    except (OSError, ValueError, TypeError):
        pass
    return {}


def epic_library_records(access_token):
    records = []
    cursor = ""
    while True:
        params = {"includeMetadata": "true"}
        if cursor:
            params["cursor"] = cursor
        url = EPIC_LIBRARY_URL + "?" + urlencode(params)
        obj = epic_retry(lambda: http_json(url, headers={"Authorization": f"bearer {access_token}"}, timeout=30))
        if not isinstance(obj, dict):
            break
        batch = obj.get("records") or []
        records.extend(x for x in batch if isinstance(x, dict))
        cursor = str((obj.get("responseMetadata") or {}).get("nextCursor") or "").strip()
        if not cursor:
            break
    return records


def _epic_app_from_item(item):
    if not isinstance(item, dict):
        return ""
    for release in item.get("releaseInfo") or []:
        if not isinstance(release, dict):
            continue
        app = str(release.get("appId") or "").strip()
        plats = release.get("platform") or []
        plats_l = [str(x).lower() for x in plats] if isinstance(plats, list) else [str(plats).lower()]
        if app and (not plats_l or "windows" in plats_l):
            return app
    return ""


def epic_installation_ledgers():
    """Find the installation database used by recent Epic launchers."""
    roots = []
    if winreg is not None:
        try:
            with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"Software\Epic Games\EpicGamesLauncher") as key:
                value, _ = winreg.QueryValueEx(key, "AppDataPath")
                if value:
                    roots.append(Path(os.path.expandvars(str(value))))
        except OSError:
            pass
    local = os.environ.get("LOCALAPPDATA")
    if local:
        roots.append(Path(local) / "com.epicgames.eglv2")
    return tuple(root / "installations.jsonl" for root in dict.fromkeys(roots))


def _windows_drives():
    if os.name != "nt":
        return []
    try:
        mask = ctypes.windll.kernel32.GetLogicalDrives()
        # DRIVE_FIXED only: never wake network shares or empty card readers.
        return [Path(f"{chr(65 + i)}:\\") for i in range(26) if mask >> i & 1
                and ctypes.windll.kernel32.GetDriveTypeW(f"{chr(65 + i)}:\\") == 3]
    except (AttributeError, OSError):
        return []


def _epic_folder_games(roots=None, library=None):
    """Match Epic game folders on disk with the last synchronized library.

    Folders only prove that a game is installed. The build name stored inside
    (``SugarStaging`` for Rocket League) is not the launcher identifier, so the
    identity always comes from the library.
    """
    if library is None:
        library = load_provider_cache().get("epic") or []
    if roots is None:
        roots = [Path(os.environ[name]) / "Epic Games" for name in ("ProgramFiles", "ProgramFiles(x86)")
                 if os.environ.get(name)]
        for drive in _windows_drives():
            roots += [drive / "Epic Games", drive / "Program Files" / "Epic Games", drive / "Games"]
    folders = {}
    for root in dict.fromkeys(roots):
        try:
            for folder in list(root.iterdir())[:300]:
                store = folder / ".egstore"
                if next(store.glob("*.manifest"), None) and not any((store / n).exists() for n in ("Pending", "bps")):
                    folders.setdefault(_epic_folder_key(folder.name), folder)
        except OSError:
            continue
    rows = {}
    for game in library:
        parts = str(game.get("launcher_id") or "").split(":") if isinstance(game, dict) else []
        if len(parts) != 3 or not all(parts):
            continue
        old = Path(str(game.get("install_path") or "")).name
        folder = folders.get(_epic_folder_key(old)) or folders.get(_epic_folder_key(game.get("name")))
        if not folder:
            continue
        ns, cid, app = parts
        rows[(ns, cid)] = rows[("app", app)] = {
            "namespace": ns, "catalog_id": cid, "app_name": app, "path": str(folder),
            "name": str(game.get("name") or ""), "manifest_path": "", "installing": False}
    return rows


def _epic_folder_key(name):
    return re.sub(r"[^a-z0-9]", "", normalize_text(str(name or "")))


def epic_installed_games(include_incomplete=False):
    """Read legacy manifests and the current Epic installation ledger."""
    program_data = Path(os.environ.get("PROGRAMDATA") or r"C:\ProgramData")
    manifests = program_data / "Epic" / "EpicGamesLauncher" / "Data" / "Manifests"
    out = {}
    for path in manifests.glob("*.item") if manifests.is_dir() else ():
        try:
            obj = json.loads(path.read_text(encoding="utf-8-sig", errors="replace"))
            if not isinstance(obj, dict):
                continue
            app = str(obj.get("AppName") or "").strip()
            main_app = str(obj.get("MainGameAppName") or app).strip()
            if bool(obj.get("bIsDlc")) or (main_app and app and main_app != app):
                continue
            incomplete = bool(obj.get("bIsIncompleteInstall"))
            if incomplete and not include_incomplete:
                continue
            ns = str(obj.get("CatalogNamespace") or obj.get("Namespace") or "").strip()
            cid = str(obj.get("CatalogItemId") or obj.get("ItemId") or "").strip()
            loc = str(obj.get("InstallLocation") or "").strip()
            display = str(obj.get("DisplayName") or "").strip()
            if not loc or not Path(loc).is_dir():
                continue
            row = {"namespace": ns, "catalog_id": cid, "app_name": app, "path": loc, "name": display,
                   "manifest_path": str(path), "installing": incomplete}
            if ns and cid:
                out[(ns, cid)] = row
            if app:
                out[("app", app)] = row
        except Exception:
            continue
    # The new launcher writes append-only revisions. The last valid revision
    # of each installation is authoritative, including an incomplete update.
    latest = {}
    for ledger in epic_installation_ledgers():
        path = ledger if ledger.is_file() else ledger.with_name(ledger.name + ".prev")
        if not path.is_file():
            continue
        try:
            with path.open("r", encoding="utf-8-sig", errors="replace") as stream:
                for line in stream:
                    try:
                        obj = json.loads(line)
                        if not isinstance(obj, dict):
                            continue
                        ns = str(obj.get("namespace") or "").strip()
                        cid = str(obj.get("itemId") or "").strip()
                        app = str(obj.get("artifactId") or "").strip()
                        loc = str(obj.get("dir") or "").strip()
                        if (not ns or not cid or not app or not loc
                                or str(obj.get("platform") or "").lower() != "windows"
                                or not isinstance(obj.get("complete"), bool)):
                            continue
                        latest[(ns, cid, app)] = (obj, path)
                    except (ValueError, TypeError):
                        continue
        except OSError:
            continue
    for (ns, cid, app), (obj, path) in latest.items():
        old = out.pop((ns, cid), None)
        if old:
            out.pop(("app", old["app_name"]), None)
        out.pop(("app", app), None)
        incomplete = not obj["complete"]
        loc = str(obj["dir"])
        if (incomplete and not include_incomplete) or not Path(loc).is_dir():
            continue
        row = {"namespace": ns, "catalog_id": cid, "app_name": app,
               "path": loc, "name": str((old or {}).get("name") or ""), "manifest_path": str(path),
               "installing": incomplete}
        out[(ns, cid)] = row
        out[("app", app)] = row
    # Neither database exists (moved or renamed by a launcher update).
    if not latest and not out:
        out.update(_epic_folder_games())
    return out


def _atomic_write_json(path: Path, obj):
    """Atomically replace a JSON file while preserving a one-file backup."""
    path = Path(path)
    tmp = path.with_suffix(path.suffix + ".vault.tmp")
    backup = path.with_suffix(path.suffix + ".vault.bak")
    data = json.dumps(obj, indent=2, ensure_ascii=False)
    if path.exists():
        try:
            backup.write_bytes(path.read_bytes())
        except Exception:
            pass
    tmp.write_text(data, encoding="utf-8")
    os.replace(tmp, path)


def _epic_local_manifest_for(source_id: str, launcher_id: str = "", installed_games=None):
    source_id = str(source_id or "").strip()
    launcher_id = str(launcher_id or "").strip()
    local = None
    try:
        if installed_games is None:
            installed_games = epic_installed_games()
        if ":" in source_id:
            ns, cid = source_id.split(":", 1)
            local = installed_games.get((ns, cid))
        if local is None and launcher_id:
            app_name = launcher_id.rsplit(":", 1)[-1]
            local = installed_games.get(("app", app_name))
    except Exception:
        local = None
    return local


def _epic_exact_launcher_id(source_id: str, launcher_id: str = "", installed_games=None) -> str:
    local = _epic_local_manifest_for(source_id, launcher_id, installed_games)
    if local:
        ns = str(local.get("namespace") or "").strip()
        cid = str(local.get("catalog_id") or "").strip()
        app = str(local.get("app_name") or "").strip()
        if ns and cid and app:
            return f"{ns}:{cid}:{app}"
    return str(launcher_id or "").strip()


def epic_game_uri(source_id, launcher_id, action, installed_games=None):
    exact_id = _epic_exact_launcher_id(source_id, launcher_id, installed_games)
    if not exact_id or len(exact_id.split(":")) not in {1, 3} or not all(exact_id.split(":")):
        raise RuntimeError("Epic no ha facilitado el identificador de instalación de este juego.")
    query = "action=launch&silent=true" if action == "play" else "action=installer"
    return f"com.epicgames.launcher://apps/{quote(exact_id, safe='')}?{query}"


def epic_open_game(source_id, launcher_id, action, installed_games=None):
    open_launcher_uri(epic_game_uri(source_id, launcher_id, action, installed_games))


def _epic_offline_library(exc):
    """Last synchronized library with the install state read from this PC."""
    expired = isinstance(exc, EpicSessionExpired)
    log(f"Epic online sync unavailable ({type(exc).__name__}); using the last synchronized library")
    installed = epic_installed_games(include_incomplete=True)
    games = []
    seen = set()
    for old in load_provider_cache().get("epic") or []:
        if not isinstance(old, dict) or not old.get("source_id"):
            continue
        game = dict(old)
        app = str(game.get("launcher_id") or "").rsplit(":", 1)[-1]
        local = installed.get(tuple(str(game["source_id"]).split(":", 1))) or installed.get(("app", app))
        game.update(installed=bool(local) and not local.get("installing", False),
                    installing=bool((local or {}).get("installing")),
                    install_path=str((local or {}).get("path") or ""))
        seen.add(app.casefold())
        games.append(game)
    for local in installed.values():
        app, ns, cid = (str(local.get(k) or "") for k in ("app_name", "namespace", "catalog_id"))
        if not app or not ns or not cid or app.casefold() in seen or ns.casefold() in {"ue", "unrealengine"}:
            continue
        name = _epic_load_title_cache().get(f"{ns}:{cid}") or _epic_install_title(local) or _epic_readable_title(app)
        if not name or _epic_component_app(app, name):
            continue
        seen.add(app.casefold())
        games.append({
            "key": f"epic:{ns}:{cid}", "name": name, "source": "epic", "source_id": f"{ns}:{cid}",
            "launcher_id": f"{ns}:{cid}:{app}", "installed": not local.get("installing", False),
            "installing": bool(local.get("installing")), "install_path": str(local.get("path") or ""),
            "file_count": 0, "total_size": 0, "part_count": 0, "min_part": None,
            "max_part": None, "latest_date": None, "categories": {},
        })
    games.sort(key=lambda g: str(g.get("name") or "").casefold())
    if expired:
        return games, "La sesión de Epic ha caducado. Vuelve a conectarla en Ajustes."
    return games, "Sin conexión con Epic. Mostrando tu última biblioteca; se reintentará sola."


def scan_epic_library():
    """Synchronize the user's Epic *library*, then mark local install state.

    Library ownership and installation are deliberately separate: the account
    library decides what is shown; local .item manifests only decide whether the
    card says INSTALADO.  The launcher asset feed supplements missing/special
    free-to-play titles such as Fortnite.
    """
    connected = bool(load_epic_session().get("refresh_token"))
    try:
        token = epic_login_with_refresh() if connected else ""
        try:
            records = epic_library_records(token) if token else []
        except urllib.error.HTTPError as exc:
            if exc.code != 401:
                raise
            epic_forget_access_token()
            token = epic_login_with_refresh()
            records = epic_library_records(token)
    except Exception as exc:
        if not (isinstance(exc, EpicSessionExpired) or _epic_is_transient(exc)):
            raise
        return _epic_offline_library(exc)
    account_id = str(load_epic_session().get("account_id") or "")
    playtimes = epic_playtime_seconds(token, account_id) if account_id else {}
    previous = {str(g.get("source_id") or ""): g for g in load_provider_cache().get("epic") or []
                if isinstance(g, dict)}
    assets = []
    try:
        assets_obj = epic_retry(lambda: http_json(
            EPIC_ASSETS_URL + "?" + urlencode({"label": "Live"}),
            headers={"Authorization": f"bearer {token}"}, timeout=30,
        )) if token else []
        assets = assets_obj if isinstance(assets_obj, list) else (assets_obj.get("elements") if isinstance(assets_obj, dict) else [])
        assets = [a for a in (assets or []) if isinstance(a, dict)]
    except Exception:
        assets = []
        log("Epic assets supplement failed:\n" + traceback.format_exc())

    installed = epic_installed_games(include_incomplete=True)
    title_cache = _epic_load_title_cache()
    learned_titles = {}
    assets_by_key = {}
    assets_by_app = {}
    for a in assets:
        ns = str(a.get("namespace") or "").strip()
        cid = str(a.get("catalogItemId") or "").strip()
        app = str(a.get("appName") or "").strip()
        if ns and cid:
            assets_by_key.setdefault((ns, cid), a)
        if app:
            assets_by_app.setdefault(app, a)

    candidates = {}
    # Account library is authoritative.
    for rec in records:
        ns = str(rec.get("namespace") or "").strip()
        cid = str(rec.get("catalogItemId") or "").strip()
        if not ns or not cid or ns.lower() in {"ue", "unrealengine"}:
            continue
        candidates[(ns, cid)] = {"record": rec, "asset": assets_by_key.get((ns, cid))}

    # Supplement installable assets. This is especially useful for F2P titles
    # whose base app can be represented oddly in the account library feed.
    for (ns, cid), asset in assets_by_key.items():
        if ns.lower() in {"ue", "unrealengine"}:
            continue
        candidates.setdefault((ns, cid), {"record": None, "asset": asset})

    games = []
    def one(kv):
        (ns, cid), data = kv
        rec = data.get("record") or {}
        asset = data.get("asset") or {}
        item = epic_catalog_item(token, ns, cid)
        local = installed.get((ns, cid))
        if item is not None and not epic_item_is_game(item):
            return None

        cache_key = f"{ns}:{cid}"
        title = (_epic_readable_title((item or {}).get("title")) or
                 _epic_readable_title(rec.get("sandboxName")) or
                 title_cache.get(cache_key) or _epic_install_title(local))
        app = str(asset.get("appName") or (local or {}).get("app_name") or _epic_app_from_item(item) or rec.get("appName") or "").strip()
        if _epic_component_app(app, title):
            return None

        # A catalog miss is allowed for a valid local base-game manifest and for
        # a title Epic already confirmed as a game: a dropped request must not
        # remove an owned game from the library.
        known = previous.get(cache_key)
        if item is None and not local and not title_cache.get(cache_key) and not known:
            return None
        if not title:
            title = "Fortnite" if app.casefold() == "fortnite" else _epic_readable_title(app)
        if not title:
            title = f"Juego de Epic Games ({cid[:8]})"
        if item is not None and _epic_readable_title(item.get("title")):
            learned_titles[cache_key] = title

        if not local and app:
            local = installed.get(("app", app))
        launcher_id = f"{ns}:{cid}:{app}" if app else f"{ns}:{cid}"
        return {
            "key": f"epic:{ns}:{cid}", "name": title, "source": "epic", "source_id": f"{ns}:{cid}",
            "account_id": account_id,
            "launcher_id": launcher_id, "installed": bool(local) and not local.get("installing", False),
            "playtime_minutes": epic_game_playtime_minutes(playtimes, app),
            "installing": bool((local or {}).get("installing")),
            "metadata": epic_game_metadata(item) or (known or {}).get("metadata"),
            "install_path": str((local or {}).get("path") or ""),
            "file_count": 0, "total_size": 0, "part_count": 0, "min_part": None,
            "max_part": None, "latest_date": None, "categories": {},
        }

    with ThreadPoolExecutor(max_workers=6, thread_name_prefix="epic-library") as pool:
        futs = [pool.submit(one, row) for row in candidates.items()]
        for fut in as_completed(futs):
            try:
                g = fut.result()
                if g:
                    games.append(g)
            except Exception:
                log("Epic library row failed:\n" + traceback.format_exc())

    # Always preserve valid locally installed base games even if a transient
    # account/catalog response omitted them.
    seen_apps = {str(g.get("launcher_id") or "").rsplit(":", 1)[-1].casefold() for g in games}
    seen_local = set()
    for local in installed.values():
        app = str(local.get("app_name") or "").strip()
        if not app or app.casefold() in seen_apps or app.casefold() in seen_local or _epic_component_app(app, local.get("name") or ""):
            continue
        seen_local.add(app.casefold())
        ns = str(local.get("namespace") or "").strip(); cid = str(local.get("catalog_id") or "").strip()
        if not ns or not cid or ns.casefold() in {"ue", "unrealengine"}:
            continue
        item = epic_catalog_item(token, ns, cid) if token else None
        if item is not None and not epic_item_is_game(item):
            continue
        cache_key = f"{ns}:{cid}"
        name = (_epic_readable_title((item or {}).get("title")) or
                title_cache.get(cache_key) or _epic_install_title(local) or
                _epic_readable_title(app) or f"Juego de Epic Games ({cid[:8]})")
        if item is not None and _epic_readable_title(item.get("title")):
            learned_titles[cache_key] = name
        games.append({
            "key": f"epic:{ns}:{cid}", "name": name, "source": "epic", "source_id": f"{ns}:{cid}",
            "account_id": account_id,
            "launcher_id": f"{ns}:{cid}:{app}", "installed": not local.get("installing", False), "installing": bool(local.get("installing")), "install_path": str(local.get("path") or ""),
            "playtime_minutes": epic_game_playtime_minutes(playtimes, app),
            "metadata": epic_game_metadata(item),
            "file_count": 0, "total_size": 0, "part_count": 0, "min_part": None,
            "max_part": None, "latest_date": None, "categories": {},
        })

    # Deduplicate editions/duplicate entitlements by visible title. Prefer an
    # installed row, then one with an explicit AppName.
    by_title = {}
    for g in games:
        k = normalize_text(g.get("name") or "") or g["key"]
        old = by_title.get(k)
        score = (2 if g.get("installed") else 0) + (1 if str(g.get("launcher_id") or "").count(":") >= 2 else 0)
        old_score = (-1 if old is None else (2 if old.get("installed") else 0) + (1 if str(old.get("launcher_id") or "").count(":") >= 2 else 0))
        if old is None or score > old_score:
            by_title[k] = g
    games = sorted(by_title.values(), key=lambda x: x["name"].casefold())
    if learned_titles:
        title_cache.update(learned_titles)
        try:
            EPIC_TITLE_CACHE_PATH.parent.mkdir(parents=True, exist_ok=True)
            temporary = EPIC_TITLE_CACHE_PATH.with_suffix(".tmp")
            temporary.write_text(json.dumps(title_cache, ensure_ascii=False), encoding="utf-8")
            os.replace(temporary, EPIC_TITLE_CACHE_PATH)
        except OSError:
            log("No se pudo guardar la caché de títulos de Epic.")
    return games, f"{len(games)} juegos de tu biblioteca de Epic Games"


def open_launcher_uri(uri: str):
    if os.name != "nt":
        raise RuntimeError("Esta función requiere Windows.")
    try:
        os.startfile(uri)
    except OSError as exc:
        raise RuntimeError(f"Windows no pudo abrir el launcher correspondiente: {exc}") from exc


def open_packaged_game(app_id: str):
    """Activate the registered Store application through the Windows launch contract."""
    if os.name != "nt" or "!" not in app_id:
        raise ValueError("Identificador de aplicación de Windows no válido.")
    ole = ctypes.OleDLL("ole32")
    clsid = (ctypes.c_ubyte * 16).from_buffer_copy(uuid.UUID("45BA127D-10A8-46EA-8AB7-56EA9078943C").bytes_le)
    iid = (ctypes.c_ubyte * 16).from_buffer_copy(uuid.UUID("2e941141-7f97-4756-ba1d-9decde894a3d").bytes_le)
    instance = ctypes.c_void_p()
    ole.CoInitializeEx(None, 2)
    try:
        ole.CoCreateInstance(ctypes.byref(clsid), None, 1, ctypes.byref(iid), ctypes.byref(instance))
        table = ctypes.cast(instance, ctypes.POINTER(ctypes.POINTER(ctypes.c_void_p))).contents
        release = ctypes.WINFUNCTYPE(ctypes.c_ulong, ctypes.c_void_p)(table[2])
        try:
            activate = ctypes.WINFUNCTYPE(ctypes.HRESULT, ctypes.c_void_p, ctypes.c_wchar_p,
                                          ctypes.c_wchar_p, ctypes.c_uint, ctypes.POINTER(ctypes.c_ulong))(table[3])
            pid = ctypes.c_ulong()
            status = activate(instance, app_id, None, 0, ctypes.byref(pid))
            if status < 0:
                raise OSError(f"Windows no pudo abrir la aplicación (0x{status & 0xffffffff:08X}).")
            return pid.value
        finally:
            release(instance)
    finally:
        ole.CoUninitialize()


def windows_start_games_entries():
    if os.name != "nt":
        return []
    command = "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-StartApps | Select-Object Name,AppID | ConvertTo-Json -Compress"
    output = subprocess.check_output(
        ["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command],
        creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0), timeout=12,
    )
    entries = json.loads(output.decode("utf-8-sig") or "[]")
    return entries if isinstance(entries, list) else [entries]


def xbox_game_packages():
    """Find game identities declared by Gaming Services installations."""
    packages = set()
    for letter in "ABCDEFGHIJKLMNOPQRSTUVWXYZ":
        root = Path(f"{letter}:/XboxGames")
        if not root.is_dir():
            continue
        try:
            for directory in root.iterdir():
                try:
                    manifest = directory / "Content" / "MicrosoftGame.config"
                    if not manifest.is_file() or manifest.stat().st_size > 1024 * 1024:
                        continue
                    game = ET.parse(manifest).getroot()
                    identity = game.find("Identity")
                    if identity is not None and game.find("ExecutableList/Executable") is not None:
                        packages.add(identity.get("Name", "").casefold())
                except (OSError, ET.ParseError):
                    continue
        except OSError:
            continue
    return packages


def scan_microsoft_store_library():
    packages = xbox_game_packages() if os.name == "nt" else set()
    known = {"robloxcorporation.robloxgdk", "microsoft.minecraftdungeons"}
    excluded = {"microsoft.minecraftuwp", "microsoft.minecraftwindowsbeta",
                "microsoft.microsoftsolitairecollection", "microsoft.4297127d64ec6",
                "microsoft.gamingapp", "microsoft.gamingservices"}
    games = []
    for entry in windows_start_games_entries():
        name = str(entry.get("Name") or "").strip()
        app_id = str(entry.get("AppID") or "")
        package = app_id.split("!", 1)[0].rsplit("_", 1)[0].casefold()
        if (not name or "!" not in app_id or package not in packages | known
                or package in excluded
                or "launcher" in name.casefold()):
            continue
        games.append({"name": name, "source": "microsoft", "source_id": app_id,
                      "launcher_id": app_id, "installed": True})
    games.sort(key=lambda game: game["name"].casefold())
    return games, f"{len(games)} videojuegos detectados en Windows"


def scan_minecraft_launcher_library():
    entries = windows_start_games_entries()
    launcher = next((x["AppID"] for x in entries
                     if str(x.get("AppID") or "").casefold().startswith(
                         "microsoft.4297127d64ec6_8wekyb3d8bbwe!")), "")
    bedrock = next((x["AppID"] for x in entries if str(x.get("AppID") or "").casefold().startswith(
        "microsoft.minecraftuwp_8wekyb3d8bbwe!")), "")
    root = Path(os.environ.get("APPDATA") or "") / ".minecraft"
    try:
        versions = any(p.is_file() and p.parent.name == p.stem
                       for p in (root / "versions").glob("*/*.json"))
    except OSError:
        versions = False
    games = []
    if launcher and versions:
        games.append({"name": "Minecraft: Java Edition", "source": "minecraft", "source_id": "java",
                      "launcher_id": launcher, "installed": True})
    if bedrock:
        games.append({"name": "Minecraft: Bedrock Edition", "source": "minecraft", "source_id": "bedrock",
                      "launcher_id": bedrock, "installed": True})
    return games, f"{len(games)} ediciones de Minecraft detectadas"



# Telegram Desktop integration. The native client is responsible for the actual
# transfer: no Telegram session files, cookies, or tdata are read by Vault.
# Channel IDs are the positive numeric IDs exposed by Telethon's Channel entity.
def telegram_desktop_link(entity, message_id):
    try:
        mid = int(message_id)
        if mid <= 0:
            return None
        username = str(getattr(entity, "username", "") or "").strip()
        if username and re.fullmatch(r"[A-Za-z0-9_]{5,32}", username):
            return f"https://t.me/{username}/{mid}"
        channel_id = int(getattr(entity, "id", 0) or 0)
        if channel_id > 0 and type(entity).__name__ == "Channel":
            return f"tg://privatepost?channel={channel_id}&post={mid}"
    except (ValueError, TypeError, OverflowError):
        pass
    return None


def telegram_desktop_download_roots():
    """Only normal user download folders; do not inspect private Telegram tdata."""
    home = Path(os.environ.get("USERPROFILE") or Path.home())
    custom = os.getenv("TV_TELEGRAM_DESKTOP_DOWNLOADS", "").strip()
    roots = ([Path(os.path.expandvars(custom)).expanduser()] if custom else [])
    roots.extend((home / "Downloads" / "Telegram Desktop", home / "Downloads"))
    seen = set()
    for root in roots:
        key = os.path.normcase(os.path.abspath(str(root)))
        if key not in seen:
            seen.add(key)
            yield root


def telegram_desktop_find_download(name, size, roots=None):
    """Find a completed, exactly named and size-matched Telegram Desktop file.

    An explicit Import action is required; names/sizes cannot prove document
    identity, so imports are never marked as cryptographically verified.
    """
    if not name or safe_name(name, 190) != name or Path(name).name != name:
        return None
    try:
        size = int(size)
    except (ValueError, TypeError):
        return None
    if size <= 0:
        return None
    for folder in (roots if roots is not None else telegram_desktop_download_roots()):
        candidate = Path(folder) / name
        try:
            if candidate.is_file() and candidate.stat().st_size == size:
                return candidate
        except OSError:
            continue
    return None


def _ea_launcher_path():
    if os.name != "nt":
        return None
    folders = [Path(os.environ.get("ProgramFiles") or r"C:\Program Files"),
               Path(os.environ.get("ProgramFiles(x86)") or r"C:\Program Files (x86)")]
    for folder in folders:
        for candidate in (folder / "Electronic Arts" / "EA Desktop" / "EA Desktop" / "EALauncher.exe",
                          folder / "Electronic Arts" / "EA Desktop" / "EA Desktop" / "EADesktop.exe",
                          folder / "Origin" / "Origin.exe"):
            if candidate.is_file():
                return candidate
    return None


def _ea_app_running():
    if os.name != "nt":
        return False
    try:
        tasklist = Path(os.environ.get("SystemRoot", r"C:\Windows")) / "System32" / "tasklist.exe"
        result = subprocess.run([str(tasklist), "/FI", "IMAGENAME eq EADesktop.exe", "/FO", "CSV", "/NH"],
                                capture_output=True, timeout=4,
                                creationflags=subprocess.CREATE_NO_WINDOW)
        # tasklist uses the Windows console code page, not necessarily UTF-8.
        # Match the ASCII executable name directly and tolerate empty output.
        return result.returncode == 0 and b'"eadesktop.exe"' in (result.stdout or b'').lower()
    except (OSError, subprocess.SubprocessError):
        return False


def open_ea_app_library(minimized=False):
    launcher = _ea_launcher_path()
    if launcher is None:
        raise RuntimeError("No se ha encontrado EA app. Instálala o ejecútala desde Windows.")
    if minimized:
        os.startfile(str(launcher), show_cmd=7)  # SW_SHOWMINNOACTIVE; EA may override it.
    else:
        os.startfile(str(launcher))
    return {"ok": True, "message": "EA app abierta: entra en Biblioteca y elige Instalar para tus juegos comprados."}


def _ea_find_game_executable(install_path):
    root = Path(install_path)
    if not root.is_dir():
        return None
    # Prefer the game root to utilities in subfolders.
    dirs = [root]
    try:
        dirs.extend(p for p in root.iterdir() if p.is_dir() and not p.name.startswith("__")
                    and p.name.casefold() not in {"_installer", "redist", "support"})
    except OSError:
        return None
    candidates = []
    for folder in dirs[:80]:
        try:
            for binary in sorted(folder.glob("*.exe")):
                if binary.is_file() and not any(binary.stem.casefold().startswith(x) for x in EA_EXEC_IGNORED):
                    name = binary.stem.casefold()
                    # Prefer the base game over trials, showcases and tools.
                    extra = any(word in name for word in ("trial", "showcase", "demo", "benchmark", "server", "config", "editor"))
                    candidates.append((extra, folder != root, len(name), name, binary))
        except OSError:
            pass
    return min(candidates)[-1] if candidates else None


# EA app / Origin local inventory. This intentionally reports VERIFIED INSTALLED
# products only. EA provides no generally available public account-library API;
# cache thumbnails, .dlf licenses and empty folders are NOT proof of ownership.
EA_REGISTRY_ROOTS = (r"SOFTWARE\EA Games", r"SOFTWARE\Origin Games",
                     r"SOFTWARE\Electronic Arts\EA Games")
EA_INSTALL_VALUES = ("Install Dir", "InstallDir", "Install Path", "InstallPath",
                     "InstallFolder", "Installation Directory", "InstallLocation")
EA_TITLE_VALUES = ("DisplayName", "GameName", "Display Name", "Game Name", "Title", "Name")
EA_EXEC_IGNORED = ("unins", "setup", "install", "update", "repair", "crash", "redist",
                   "eac", "eaanticheat", "vc_redist", "dxsetup", "activation", "launcher", "cleanup")


def _ea_installer_title(install_dir: Path) -> str:
    path = install_dir / "__Installer" / "installerdata.xml"
    try:
        if not path.is_file() or path.stat().st_size > 2 * 1024 * 1024:
            return ""
        root = ET.fromstring(path.read_bytes())
        for tag in ("displayName", "gameTitle", "gameName", "title"):
            for el in root.iter():
                if el.tag.rsplit("}", 1)[-1].casefold() == tag.casefold() and (el.text or "").strip():
                    return el.text.strip()
    except (OSError, ET.ParseError, ValueError):
        pass
    return ""


def _ea_installer_content_id(install_dir: Path) -> str:
    """Use EA's own installer metadata, never a Connectel library identity."""
    path = install_dir / "__Installer" / "installerdata.xml"
    try:
        if not path.is_file() or path.stat().st_size > 2 * 1024 * 1024:
            return ""
        root = ET.fromstring(path.read_bytes())
        for element in root.iter():
            if element.tag.rsplit("}", 1)[-1].casefold() == "contentid":
                value = (element.text or "").strip()
                if re.fullmatch(r"[A-Za-z0-9._:-]{2,180}", value):
                    return value
    except (OSError, ET.ParseError, ValueError):
        pass
    return ""


def _ea_executable_exists(install_dir: Path) -> bool:
    """Check plausible game binaries, excluding installer/redistributable tools."""
    if not install_dir.is_dir():
        return False
    folders = [install_dir]
    try:
        folders.extend(p for p in install_dir.iterdir() if p.is_dir() and not p.name.startswith("__")
                       and p.name.casefold() not in {"_installer", "__installer", "redist", "support"})
    except OSError:
        return False
    for folder in folders[:80]:
        try:
            for path in folder.glob("*.exe"):
                n = path.stem.casefold()
                if path.is_file() and not any(n.startswith(x) for x in EA_EXEC_IGNORED):
                    return True
        except OSError:
            pass
    return False


def _ea_has_staged_files(install_dir: Path) -> bool:
    """EA's DiP staging files indicate unfinished install/update work.

    Presence does not prove a download is currently active or expose a
    percentage; paused and interrupted work can leave these files behind.
    """
    if not install_dir.is_dir():
        return False
    folders = [install_dir]
    try:
        folders.extend(p for p in install_dir.iterdir() if p.is_dir() and not p.is_symlink())
        for folder in folders[:80]:
            if next(folder.glob('*_DiP_Staged'), None) is not None:
                return True
    except (OSError, ValueError):
        return False
    return False


def _ea_game_record(name: str, install_dir: str, product_id: str = "", source: str = "registry"):
    """Validate a current installation before displaying it in Vault."""
    path = Path(os.path.expandvars(os.path.expanduser(str(install_dir or "").strip().strip('"'))))
    if not path.is_absolute() or not path.is_dir():
        return None
    meta = path / "__Installer" / "installerdata.xml"
    has_meta = meta.is_file()
    has_binary = _ea_executable_exists(path)
    has_staged = _ea_has_staged_files(path)
    if not (has_meta or has_binary or has_staged):
        return None
    title = str(name or "").strip()
    if not title or title.isdecimal() or re.fullmatch(r"[A-Z]{2,}-[A-Z0-9:]+", title):
        title = _ea_installer_title(path) or path.name
    title = re.sub(r"[\x00-\x1f]", " ", title).strip()
    if len(title) < 2 or not normalize_text(title):
        return None
    product_id = str(product_id or "").strip()
    normalized_path = str(path.resolve()).casefold()
    identity = hashlib.sha256((product_id + "\n" + normalized_path).encode("utf-8")).hexdigest()[:20]
    return {
        "key": f"ea:{identity}", "name": title, "source": "ea", "source_id": identity,
        "launcher_id": product_id, "content_id": _ea_installer_content_id(path), "installed": has_binary and not has_staged,
        "installing": has_staged or (has_meta and not has_binary), "install_path": str(path),
        "evidence": source + (" + installer metadata" if has_meta else " + game executable"),
        "file_count": 0, "total_size": 0, "part_count": 0, "min_part": None,
        "max_part": None, "latest_date": None, "categories": {},
    }


def _ea_registry_records():
    if winreg is None:
        return []
    rows = []
    for view in (getattr(winreg, "KEY_WOW64_64KEY", 0), getattr(winreg, "KEY_WOW64_32KEY", 0)):
        for root in EA_REGISTRY_ROOTS:
            try:
                root_key = winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, root, 0, winreg.KEY_READ | view)
            except OSError:
                continue
            with root_key:
                index = 0
                while index < 3000:
                    try:
                        sub = winreg.EnumKey(root_key, index)
                    except OSError:
                        break
                    index += 1
                    try:
                        game_key = winreg.OpenKey(root_key, sub, 0, winreg.KEY_READ | view)
                    except OSError:
                        continue
                    with game_key:
                        def value(names):
                            for candidate in names:
                                try:
                                    val, _ = winreg.QueryValueEx(game_key, candidate)
                                    if isinstance(val, str) and val.strip():
                                        return val.strip()
                                except OSError:
                                    pass
                            return ""
                        directory = value(EA_INSTALL_VALUES)
                        title = value(EA_TITLE_VALUES) or sub
                        product = value(("Product ID", "ProductId", "ContentID", "ContentId")) or sub
                        if directory:
                            rows.append((title, directory, product, "EA registry"))
    return rows


def _ea_origin_manifest_records():
    """Legacy Origin manifests: only completed installations with a current directory."""
    from urllib.parse import unquote_plus
    home = Path(os.getenv("PROGRAMDATA") or r"C:\ProgramData") / "Origin" / "LocalContent"
    rows = []
    if not home.is_dir():
        return rows
    try:
        paths = home.glob("*/*.mfst")
        for i, manifest in enumerate(paths):
            if i >= 1500:
                break
            try:
                if manifest.stat().st_size > 1024 * 1024:
                    continue
                raw = manifest.read_text(encoding="utf-8-sig", errors="replace")
                fields = parse_qs(raw, keep_blank_values=True)
                # Older Origin manifests are URL-encoded k=v records.
                directory = (fields.get("dipinstallpath") or fields.get("dipInstallPath") or [""])[0]
                state = str((fields.get("currentstate") or fields.get("previousstate") or [""])[0]).casefold()
                if state not in {"kcompleted", "kreadytostart", "completed", "ready"}:
                    continue
                product = str((fields.get("id") or [manifest.stem])[0])
                title = manifest.parent.name
                if directory:
                    rows.append((title, unquote_plus(directory), product, "Origin manifest"))
            except (OSError, ValueError):
                pass
    except OSError:
        pass
    return rows


def _ea_config_install_roots():
    """Read only EA app download-path settings, never account/session caches.

    This is discovery, not proof of an installed or owned game.
    """
    roots = []
    bases = [
        Path(os.environ.get("PROGRAMDATA") or r"C:\ProgramData") / "EA Desktop",
        Path(os.environ.get("LOCALAPPDATA") or (Path.home() / "AppData" / "Local")) / "Electronic Arts" / "EA Desktop",
    ]
    path_re = re.compile(r"(?im)^\s*(?:user\.downloadinplacedir|downloadinplacedir|downloadpath|installlocation)\s*[=:]\s*[\"']?(.+?)[\"']?\s*$")
    for base in bases:
        if not base.is_dir():
            continue
        found = 0
        # EA has used user_*.ini in multiple releases. Limit both depth and
        # file size; never search or emit tokens/user account identifiers.
        for pattern in ("*.ini", "user_*.ini", "*/user_*.ini", "*/*.ini", "*/*/*.ini"):
            for file in base.glob(pattern):
                if found >= 80:
                    break
                found += 1
                try:
                    if not file.is_file() or file.stat().st_size > 256 * 1024:
                        continue
                    data = file.read_text(encoding="utf-8-sig", errors="replace")
                    for match in path_re.finditer(data):
                        value = match.group(1).strip().strip('\"\'')
                        # A path like C:\Program Files\EA Games is allowed, URLs aren't.
                        if value and not value.casefold().startswith(("http:", "https:")):
                            roots.append(Path(os.path.expandvars(value)))
                except (OSError, ValueError):
                    continue
    return roots


def _ea_install_data():
    """Games EA app has prepared on this PC: {title key: (title, content id)}.

    EA keeps ProgramData\\EA Desktop\\InstallData\\<title>\\base-<content id>
    even after uninstalling, so this proves the title, never the installation.
    """
    root = Path(os.environ.get("PROGRAMDATA") or r"C:\ProgramData") / "EA Desktop" / "InstallData"
    found = {}
    try:
        folders = [p for p in root.iterdir() if p.is_dir()][:500]
    except OSError:
        return found
    for folder in folders:
        try:
            ids = sorted(p.name[5:] for p in folder.iterdir() if p.is_dir() and p.name.startswith("base-"))
        except OSError:
            continue
        ids = [value for value in ids if re.fullmatch(r"[A-Za-z0-9._:-]{2,180}", value)]
        key = _ea_title_key(folder.name)
        if ids and key:
            found[key] = (folder.name, ids[0])
    return found


def _ea_install_data_records(install_data, roots=None):
    """Look for those titles in the usual folders of every fixed drive."""
    if roots is None:
        roots = list(_ea_install_roots())
        for drive in _windows_drives():
            roots += [drive / "EA Games", drive / "Program Files" / "EA Games", drive / "Origin Games",
                      drive / "Games", drive]
    records = []
    for title, content_id in install_data.values():
        for root in dict.fromkeys(roots):
            folder = Path(root) / title
            if (folder / "__Installer" / "installerdata.xml").is_file():
                records.append((title, str(folder), content_id, "EA install data"))
    return records


def _ea_install_roots():
    """Discover installation roots, including configured folders on other drives."""
    roots = []
    for env in ("ProgramFiles", "PROGRAMFILES", "ProgramFiles(x86)"):
        value = os.environ.get(env)
        if value:
            roots += [Path(value) / "EA Games", Path(value) / "Origin Games"]
    # Windows fallback; for tests on another OS there are no implicit C: roots.
    if os.name == "nt":
        roots += [Path(r"C:\Program Files\EA Games"), Path(r"C:\Program Files (x86)\Origin Games")]
    roots += _ea_config_install_roots()
    unique = []
    seen = set()
    for p in roots:
        try:
            key = os.path.normcase(os.path.abspath(str(p)))
            if key not in seen and p.is_dir():
                seen.add(key)
                unique.append(p)
        except (OSError, ValueError):
            pass
    return unique


def _ea_filesystem_records(roots=None):
    """Find actual game folders in EA install roots without a whole-drive scan."""
    records = []
    for root in roots if roots is not None else _ea_install_roots():
        try:
            if not Path(root).is_dir():
                continue
            for idx, folder in enumerate(Path(root).iterdir()):
                if idx >= 1000:
                    break
                if not folder.is_dir() or folder.name.casefold() in {
                    "__installer", "cache", "redist", "redistributables", "ea desktop", "origin"}:
                    continue
                if (folder / "__Installer" / "installerdata.xml").is_file() or _ea_executable_exists(folder) or _ea_has_staged_files(folder):
                    records.append((_ea_installer_title(folder) or folder.name,
                                    str(folder), "", "EA installation folder"))
        except (OSError, ValueError):
            pass
    return records


def _ea_uninstall_records(install_path=None):
    """Read Windows Add/Remove Programs entries, filtered to EA publishers.

    Requires both EA publisher evidence and a validated install directory.
    Generic EA launchers and services are explicitly excluded.
    """
    if winreg is None:
        return []
    rows = []
    uninstall = r"SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall"
    for hive in (winreg.HKEY_LOCAL_MACHINE, winreg.HKEY_CURRENT_USER):
        for view in (getattr(winreg, "KEY_WOW64_64KEY", 0), getattr(winreg, "KEY_WOW64_32KEY", 0)):
            try:
                parent = winreg.OpenKey(hive, uninstall, 0, winreg.KEY_READ | view)
            except OSError:
                continue
            with parent:
                for idx in range(6000):
                    try:
                        sub_name = winreg.EnumKey(parent, idx)
                    except OSError:
                        break
                    try:
                        entry = winreg.OpenKey(parent, sub_name, 0, winreg.KEY_READ | view)
                    except OSError:
                        continue
                    with entry:
                        def value(name):
                            try:
                                result, _ = winreg.QueryValueEx(entry, name)
                                return str(result).strip() if isinstance(result, str) else ""
                            except OSError:
                                return ""
                        publisher = value("Publisher").casefold()
                        name = value("DisplayName")
                        folder = value("InstallLocation")
                        # Do not sweep third-party games via a generic path.
                        if (not folder or not name or not any(w in publisher for w in
                                ("electronic arts", "ea games", "ea swiss", "ea digital illusions", "ea sports"))):
                            continue
                        if any(x in name.casefold() for x in
                               ("ea app", "ea desktop", "origin", "ea anticheat", "ea background service")):
                            continue
                        if install_path is not None:
                            path = os.path.expandvars(folder.strip('"'))
                            if os.path.normcase(os.path.normpath(path)) == os.path.normcase(os.path.normpath(install_path)):
                                command = value("UninstallString")
                                if command:
                                    rows.append(command)
                        else:
                            rows.append((name, folder, sub_name, "EA uninstall registry"))
    return rows


def write_ea_diagnostic(report):
    """Safe to share: no game names, paths, credentials, usernames or IDs."""
    path = APP_DIR / "ea_diagnostico.txt"
    keys = ("install_roots", "filesystem_candidates", "ea_registry_candidates",
            "uninstall_candidates", "origin_candidates", "install_data_titles", "confirmed_games", "reason")
    lines = ["TelegramVault EA app · diagnóstico v4.30", "No contiene rutas, nombres, cuentas ni contraseñas."]
    lines += [f"{key}: {report.get(key, 0)}" for key in keys]
    try:
        path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    except OSError:
        pass


def ea_local_signature():
    """Track changed Origin metadata and EA install-directory entries."""
    origin = Path(os.getenv("PROGRAMDATA") or r"C:\ProgramData") / "Origin" / "LocalContent"
    roots = _ea_install_roots()[:20]
    markers = []
    for root in roots:
        markers.append((str(root), _dir_marker(root, "*")))
        try:
            for index, folder in enumerate(root.iterdir()):
                if index >= 100: break
                if folder.is_dir() and not folder.is_symlink():
                    markers.append((str(folder), _ea_has_staged_files(folder), _ea_executable_exists(folder)))
        except (OSError, ValueError):
            pass
    prepared = Path(os.getenv("PROGRAMDATA") or r"C:\ProgramData") / "EA Desktop" / "InstallData"
    return (_dir_marker(origin, "*/*.mfst"), _dir_marker(prepared, "*/base-*")) + tuple(markers)


def _ea_resolve_records(records):
    """Pure cross-validation helper: stale records never enter the library."""
    by_path = {}
    for name, directory, product, origin in records:
        game = _ea_game_record(name, directory, product, origin)
        if not game:
            continue
        key = os.path.normcase(os.path.normpath(game["install_path"]))
        previous = by_path.get(key)
        if previous is None or ("registry" in origin.lower() and "registry" not in previous["evidence"].lower()):
            by_path[key] = game
    return sorted(by_path.values(), key=lambda game: game["name"].casefold())


def _ea_visible_library(navigate=False):
    reader = Path(__file__).with_name("ea_library_reader.exe")
    if os.name != "nt" or not reader.is_file():
        return None
    args = [str(reader)]
    if navigate:
        args.append("--library")
    try:
        result = subprocess.run(args, capture_output=True, text=True, encoding="utf-8-sig",
                                creationflags=subprocess.CREATE_NO_WINDOW, timeout=18, check=True)
        titles = json.loads(result.stdout)
        if isinstance(titles, list):
            return [s.strip() for s in titles if isinstance(s, str) and 2 <= len(s.strip()) <= 180]
    except (OSError, ValueError, subprocess.SubprocessError):
        pass
    return None


def _ea_title_key(name):
    return normalize_text(re.sub(r"[®™©]", "", name))


def _ea_merge_visible_games(games, titles):
    """The open EA collection supplies ownership; local files supply play paths."""
    known = {_ea_title_key(game["name"]) for game in games}
    merged = list(games)
    for title in titles:
        name = _ea_title_key(title)
        if not name or name in known:
            continue
        known.add(name)
        identity = hashlib.sha256(name.encode("utf-8")).hexdigest()[:20]
        merged.append({
            "key": f"ea:library:{identity}", "name": title, "source": "ea",
            "source_id": f"library:{identity}", "installed": False, "install_path": "",
            "evidence": "EA app library", "file_count": 0, "total_size": 0, "categories": {},
        })
    return sorted(merged, key=lambda game: game["name"].casefold())


def _ea_add_content_ids(games, install_data):
    """With EA's own identifier, Instalar opens the right game directly."""
    for game in games:
        known = install_data.get(_ea_title_key(game["name"]))
        if known and not game.get("content_id"):
            game["content_id"] = known[1]
    return games


def _ea_saved_library_titles(snapshot):
    """Keep titles already confirmed by EA or a previous local installation."""
    titles = []
    seen = set()
    for path in (snapshot, snapshot.with_suffix(snapshot.suffix + ".vault.bak"),
                 APP_DIR / "providers_cache.json"):
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
            if isinstance(data, dict):
                data = [game.get("name") for game in data.get("ea", [])
                        if isinstance(game, dict)]
            if not isinstance(data, list):
                continue
            for value in data:
                title = str(value).strip() if isinstance(value, str) else ""
                key = _ea_title_key(title)
                if 2 <= len(title) <= 180 and key and key not in seen:
                    titles.append(title)
                    seen.add(key)
        except (OSError, ValueError, TypeError):
            continue
    return titles


def scan_ea_library(titles=None):
    """Merge the official EA collection with verified Windows installations."""
    if os.name != "nt" or winreg is None:
        return [], "EA: detección local disponible en Windows"
    roots = _ea_install_roots()
    filesystem = _ea_filesystem_records(roots)
    registry = _ea_registry_records()
    uninstall = _ea_uninstall_records()
    origin = _ea_origin_manifest_records()
    install_data = _ea_install_data()
    prepared = _ea_install_data_records(install_data)
    games = _ea_resolve_records(filesystem + registry + uninstall + origin + prepared)
    report = {
        "install_roots": len(roots), "filesystem_candidates": len(filesystem),
        "ea_registry_candidates": len(registry), "uninstall_candidates": len(uninstall),
        "origin_candidates": len(origin), "install_data_titles": len(install_data),
        "confirmed_games": len(games),
        "reason": ("instalaciones_confirmadas" if games else
                   "sin_carpetas_de_juegos_detectadas" if not roots else
                   "sin_instalaciones_verificadas"),
    }
    write_ea_diagnostic(report)
    if titles is None:
        titles = _ea_visible_library()
    snapshot = APP_DIR / "ea_library_titles.json"
    # The accessibility reader can return a partial non-empty view while EA
    # refreshes its collection. Never interpret absence there as unownership.
    previous = _ea_saved_library_titles(snapshot)
    all_titles = list(previous)
    seen = {_ea_title_key(title) for title in all_titles}
    for title in list(titles or []) + [game["name"] for game in games] + [t for t, _ in install_data.values()]:
        key = _ea_title_key(title)
        if key and key not in seen:
            all_titles.append(title)
            seen.add(key)
    try:
        persisted = json.loads(snapshot.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        persisted = []
    if all_titles != persisted:
        try:
            _atomic_write_json(snapshot, all_titles)
        except OSError:
            pass
    if titles is None or not titles:
        message = ("Última biblioteca sincronizada. Abre Biblioteca en EA app para actualizarla."
                   if all_titles else "Abre Biblioteca en EA app con tu cuenta y pulsa Sincronizar EA app.")
        return _ea_add_content_ids(_ea_merge_visible_games(games, all_titles), install_data), message
    merged = _ea_add_content_ids(_ea_merge_visible_games(games, all_titles), install_data)
    return merged, f"{len(merged)} juegos detectados · {len(games)} instalados"


def provider_installed_state(source: str, source_id: str, launcher_id: str = "", epic_items=None):
    source = (source or "").strip().lower()
    if source == "steam":
        steam_dir = find_steam_dir()
        if not steam_dir:
            return None
        try:
            info = steam_installed_games(steam_dir).get(int(source_id))
            return bool(info) and not info.get("installing", False)
        except (TypeError, ValueError):
            return None
    if source == "ubisoft":
        installed = ubisoft_installed_games()
        checked = False
        for raw in (source_id, launcher_id):
            try:
                gid = int(str(raw or "").strip())
            except (TypeError, ValueError):
                continue
            checked = True
            if gid in installed:
                return ubisoft_has_game_executable(installed[gid])
        return False if checked else None
    if source == "epic":
        local = epic_installed_games() if epic_items is None else epic_items
        parts = str(source_id or "").split(":", 1)
        if len(parts) == 2 and (parts[0], parts[1]) in local and not local[(parts[0], parts[1])].get("installing"):
            return True
        if launcher_id:
            app = str(launcher_id).split(":")[-1]
            if app and ("app", app) in local:
                return not bool(local[("app", app)].get("installing"))
        return False
    return None


def friendly_exception(exc):
    """Return a useful user-facing message even for exceptions such as TimeoutError whose str() is empty."""
    text = str(exc).strip()
    if text:
        return text
    if isinstance(exc, (asyncio.TimeoutError, TimeoutError)):
        return "Telegram agotó el tiempo de espera."
    return type(exc).__name__ or "Error desconocido"



def _file_marker(path: Path):
    try:
        st = path.stat()
        return (str(path), int(st.st_size), int(st.st_mtime_ns))
    except OSError:
        return (str(path), 0, 0)


def _dir_marker(path: Path, pattern="*", limit=5000):
    """Cheap change marker for launcher cache directories.

    We only need to know that something changed, not hash file contents. Names,
    sizes and mtimes are enough and avoid continuously reading large cache files.
    """
    if not path.is_dir():
        return (str(path), 0, 0, 0)
    count = 0
    total = 0
    newest = 0
    names = 0
    try:
        for entry in path.glob(pattern):
            if count >= limit:
                break
            try:
                st = entry.stat()
            except OSError:
                continue
            count += 1
            total += int(st.st_size)
            newest = max(newest, int(st.st_mtime_ns))
            # Python's hash is process-local, which is exactly what this marker needs.
            names ^= hash(entry.name)
    except OSError:
        pass
    return (str(path), count, total, newest, names)


def steam_local_signature():
    steam_dir = find_steam_dir()
    if not steam_dir:
        return ("steam-missing",)
    markers = [
        _file_marker(steam_dir / "config" / "loginusers.vdf"),
        _file_marker(steam_dir / "appcache" / "packageinfo.vdf"),
        _file_marker(steam_dir / "appcache" / "appinfo.vdf"),
        _dir_marker(steam_dir / "appcache" / "appinfo", "appinfo_*.vdf"),
        _dir_marker(steam_dir / "appcache" / "librarycache", "*"),
        _file_marker(steam_dir / "steamapps" / "libraryfolders.vdf"),
    ]
    sid = steam_current_steamid64(steam_dir)
    if sid and sid.isdigit():
        account_id = int(sid) & 0xFFFFFFFF
        user_dir = steam_dir / "userdata" / str(account_id)
        markers.extend([
            _file_marker(user_dir / "config" / "localconfig.vdf"),
            _dir_marker(user_dir / "config" / "librarycache", "*"),
            _file_marker(user_dir / "7" / "remote" / "sharedconfig.vdf"),
        ])
    roots = [steam_dir]
    try:
        text = (steam_dir / "steamapps" / "libraryfolders.vdf").read_text(encoding="utf-8", errors="ignore")
        for m in re.finditer(r'"path"\s+"([^"]+)"', text):
            root = Path(m.group(1).replace("\\\\", "\\"))
            if root not in roots:
                roots.append(root)
    except Exception:
        pass
    for root in roots:
        markers.append(_dir_marker(root / "steamapps", "appmanifest_*.acf"))
    return tuple(markers)


def ubisoft_local_signature():
    caches = find_ubisoft_caches()
    if not caches:
        return ("ubisoft-missing",)
    try:
        installed = tuple(sorted((int(k), str(v or ""), ubisoft_has_game_executable(v)) for k, v in ubisoft_installed_games().items()))
    except Exception:
        installed = ()
    return (
        tuple((str(cache),
               _file_marker(_ubisoft_config_file(cache)),
               _dir_marker(cache / "ownership", "*"),
               _dir_marker(cache / "activations", "*")) for cache in caches),
        installed,
    )


def epic_local_signature():
    program_data = Path(os.getenv("PROGRAMDATA") or r"C:\ProgramData")
    manifests = program_data / "Epic" / "EpicGamesLauncher" / "Data" / "Manifests"
    installed_db = program_data / "Epic" / "UnrealEngineLauncher" / "LauncherInstalled.dat"
    return (_dir_marker(manifests, "*.item"), _file_marker(installed_db),
            tuple((str(path), _file_marker(path), _file_marker(path.with_name(path.name + ".prev")))
                  for path in epic_installation_ledgers()))


def provider_local_signature(source: str):
    source = str(source or "").lower()
    if source == "steam":
        return steam_local_signature()
    if source == "ubisoft":
        return ubisoft_local_signature()
    if source == "epic":
        return epic_local_signature()
    if source == "ea":
        return ea_local_signature()
    return ()




# TelegramVault 4.29. Multiple Telethon iter_download calls on the SAME client
# share one MTProto sender/connection. For real acceleration, create extra
# memory-only clients which each have their own TCP connection, without copying
# or exposing the persistent Telegram .session file.
TELEGRAM_CHUNK_BYTES = 512 * 1024
TELEGRAM_PIPELINE_MIN_BYTES = 64 * 1024 * 1024
TELEGRAM_PARALLEL_MIN_BYTES = 4 * 1024 * 1024
TELEGRAM_PARALLEL_CONNECTIONS = 6
TELEGRAM_RANGE_BYTES = 8 * 1024 * 1024
TELEGRAM_TRANSFER_WAIT = tuple(
    cls for name in ("FloodWaitError", "FloodPremiumWaitError")
    if (cls := getattr(errors, name, None)) is not None
)
TELEGRAM_REFERENCE_EXPIRED = tuple(
    cls for name in ("FileReferenceExpiredError", "FilerefUpgradeNeededError")
    if (cls := getattr(errors, name, None)) is not None
)
TELEGRAM_TURBO_START = 4  # Connections opened before measuring anything.
TELEGRAM_TURBO_SAMPLE_SECONDS = 3
# Blocks half received when a transfer stops, by temporary file: a dropped
# Wi-Fi connection or a pause does not download them again.
_telegram_partial_blocks = {}
_TDLIB_DOWNLOAD_LOCK = threading.Lock()
_telegram_worker_override = contextvars.ContextVar("telegram_worker_override", default=None)


def _prefer_tdlib(mode, expected_size, account_id, temp_path):
    # A custom connection/rate limit cannot be enforced by TDLib. Existing
    # Telethon checkpoints must stay on the range path to preserve their work.
    if mode not in ("normal", "auto", "turbo") or not account_id or expected_size < TELEGRAM_PIPELINE_MIN_BYTES:
        return False
    temp_path = Path(temp_path)
    if temp_path.exists() and download_identity_path(temp_path, "resume").is_file():
        return False
    return True


def _download_with_tdlib(api_id, api_hash, account_id, message, temp_path, expected_size, progress, publish=None):
    channel = getattr(getattr(message, "peer_id", None), "channel_id", None)
    local_appdata = os.getenv("LOCALAPPDATA")
    dll = Path(__file__).with_name("tdjson.dll")
    if not channel or not account_id or not local_appdata or expected_size < TELEGRAM_PIPELINE_MIN_BYTES or not dll.is_file():
        return False
    directory = Path(local_appdata) / APP_NAME / "tdlib"
    key_file = directory / "database-key.dat"
    if not key_file.is_file() or not (directory / "linked").is_file():
        return False

    from tdlib_download import TdlibClient, TdlibError

    with _TDLIB_DOWNLOAD_LOCK:
        native = None
        publishing = False
        started = time.monotonic()
        try:
            native = TdlibClient(dll, directory, api_id, api_hash, dpapi_unprotect(key_file.read_bytes()))
            native.authorize(lambda _state, _link: None, timeout=10, allow_pairing=False)
            identity = native.request("getMe", timeout=5)
            if identity.get("id") != account_id:
                return False
            file = native.chat_document(channel, message.id, expected_size)
            # Keep any TDLib cache entry that existed before this request.
            existing_local = file.get("local") or {}
            had_local_data = bool(existing_local.get("downloaded_size") or
                                  existing_local.get("is_downloading_completed"))
            local = native.download(file, expected_size, progress)
            shutil.copyfile(local, temp_path)
            # Do not discard the native copy until the destination has been
            # committed. On cancellation or a crash it can still be reused.
            progress(expected_size, expected_size)
            if publish is not None:
                publishing = True
                publish()
                publishing = False
            if not had_local_data:
                try:
                    native.request("deleteFile", timeout=5, file_id=file["id"])
                except TdlibError:
                    pass
            elapsed = max(0.001, time.monotonic() - started)
            write_telegram_diagnostic({
                "backend": "TDLib nativo", "size_mib": round(expected_size / 1048576, 2),
                "seconds": round(elapsed, 1), "mean_mib_s": round(expected_size / (1048576 * elapsed), 2),
                "fallback": "no",
            })
            return True
        except TdlibError as exc:
            if exc.code == 429:
                raise RuntimeError(str(exc)) from exc
            log(f"Telegram: TDLib devolvió el código {exc.code}, usando Telethon.")
        except Exception as exc:
            if publishing or _telegram_is_disk_error(exc):
                raise
            log(f"Telegram: TDLib no disponible ({type(exc).__name__}), usando Telethon.")
        finally:
            if native is not None:
                native.close()
    return False


def write_telegram_diagnostic(data):
    """Aggregate transfer telemetry only: never write peer/session/file IDs."""
    data = dict(data)
    data.setdefault("diagnosis", "Sin datos suficientes para identificar el cuello de botella.")
    data.setdefault("diagnosis_confidence", "insuficiente")
    path = APP_DIR / "telegram_diagnostico.txt"
    lines = ["TelegramVault Telegram · diagnóstico v4.30",
             "Sin tokens, nombres de juegos, usuarios, chats ni archivos."]
    fields = ("backend", "mode", "cryptg", "size_mib", "verified_new_mib", "workers", "resumed_ranges",
              "fallback", "seconds", "mean_mib_s", "write_seconds", "hash_seconds", "diagnosis", "diagnosis_confidence", "error_type")
    lines.extend(f"{k}: {data.get(k, '')}" for k in fields)
    try:
        path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    except OSError:
        pass


def _telegram_transfer_diagnosis(elapsed, write_seconds, hash_seconds):
    """Report measured local costs without guessing about network/account limits."""
    if elapsed <= 0:
        return "Datos insuficientes para identificar el cuello de botella."
    if write_seconds / elapsed >= 0.25:
        return "Evidencia de tiempo elevado en escrituras; no identifica por sí sola la causa del disco."
    if hash_seconds / elapsed >= 0.25:
        return "Evidencia de tiempo elevado calculando hashes; no identifica por sí sola la causa de CPU."
    return "Sin evidencia suficiente para atribuir la velocidad a Telegram, red, CPU o disco."


def _telegram_crypto_status():
    try:
        import cryptg  # noqa: F401 - optional native crypto installed by Go
        return "nativo"
    except ImportError:
        return "Python (cryptg no instalado)"


def _telegram_worker_count(n):
    override = os.getenv("TV_DOWNLOAD_WORKERS", "").strip()
    if override.isdecimal():
        return max(1, min(int(override), 8))
    if n < 32 * 1024 * 1024:
        return 2
    if n < 256 * 1024 * 1024:
        return 4
    if n < 1024 * 1024 * 1024:
        return 6
    return 8


async def _telegram_extra_client(primary):
    """Clone only an in-memory auth key; never share SQLite sessions on disk."""
    if not isinstance(primary, TelegramClient):
        return None  # fakes/tests may share the mock client
    try:
        from telethon.sessions import MemorySession
        source = primary.session
        if not source or not source.auth_key or not source.dc_id:
            return None
        session = MemorySession()
        session.set_dc(source.dc_id, source.server_address, source.port)
        session.auth_key = source.auth_key
        clone = TelegramClient(
            session, primary.api_id, primary.api_hash,
            receive_updates=False, connection_retries=1, request_retries=2,
            retry_delay=1, flood_sleep_threshold=5,
        )
        try:
            await asyncio.wait_for(clone.connect(), timeout=8)
            if not await asyncio.wait_for(clone.is_user_authorized(), timeout=8):
                await clone.disconnect()
                return None
            return clone
        except BaseException:
            await clone.disconnect()
            raise
    except Exception as exc:
        log(f"Telegram: conexión paralela no disponible ({type(exc).__name__})")
        return None


def _telegram_resume_identity(message, expected):
    doc = getattr(message, "document", None)
    return {
        "version": 1, "document_id": str(getattr(doc, "id", "")),
        "message_id": str(getattr(message, "id", "")),
        "size": int(expected),
        "section_bytes": TELEGRAM_RANGE_BYTES,
    }


def _telegram_local_digest(path, start, length, cancel_check=None):
    h = hashlib.sha256()
    with path.open("rb") as fd:
        fd.seek(start)
        remain = length
        while remain:
            if cancel_check is not None and cancel_check():
                raise asyncio.CancelledError()
            b = fd.read(min(remain, 1024 * 1024))
            if not b:
                return ""
            h.update(b)
            remain -= len(b)
    return h.hexdigest()


def _telegram_load_resume(path: Path, state_path: Path, identity, sizes, cancel_check=None):
    completed = {}
    try:
        data = json.loads(state_path.read_text(encoding="utf-8"))
        if {k: data.get(k) for k in identity} != identity or not path.is_file() or path.stat().st_size != identity["size"]:
            return completed
        stored = data.get("hashes") or {}
        for index, size in enumerate(sizes):
            expected_hash = stored.get(str(index))
            if isinstance(expected_hash, str) and len(expected_hash) == 64:
                start = index * identity["section_bytes"]
                if _telegram_local_digest(path, start, size, cancel_check) == expected_hash:
                    completed[index] = expected_hash
    except (OSError, json.JSONDecodeError, ValueError, TypeError):
        pass
    return completed


def _telegram_save_resume(path: Path, identity, completed):
    state = dict(identity, hashes={str(k): v for k, v in completed.items()})
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(json.dumps(state, sort_keys=True), encoding="utf-8")
    os.replace(tmp, path)


def _telegram_recover_published_file(message, final_path, temp_path, expected, cancel_check=None):
    """Verify a file renamed just before an interrupted identity commit."""
    state_path = download_identity_path(temp_path, "resume")
    if expected <= 0 or temp_path.exists() or not final_path.is_file() or not state_path.is_file():
        return False
    section_bytes = 2 * 1024 * 1024 if expected < 16 * 1024 * 1024 else TELEGRAM_RANGE_BYTES
    identity = _telegram_resume_identity(message, expected)
    identity["section_bytes"] = section_bytes
    sizes = [min(section_bytes, expected - off) for off in range(0, expected, section_bytes)]
    return len(_telegram_load_resume(final_path, state_path, identity, sizes, cancel_check)) == len(sizes)


def _telegram_is_disk_error(exc):
    return isinstance(exc, OSError) and exc.errno in {
        errno.ENOSPC, errno.EACCES, errno.EROFS, errno.EIO, errno.EBADF,
    }


def download_mode():
    try:
        data = json.loads((APP_DIR / "vault-preferences.json").read_text(encoding="utf-8"))
        mode = data.get("download_mode")
        if mode in ("normal", "turbo", "auto", "custom"):
            return mode
        return "auto" if data.get("turbo_download") is True else "normal"
    except (OSError, ValueError, AttributeError):
        return "normal"


def turbo_download_enabled():
    return download_mode() != "normal"

class DownloadRateLimiter:
    """Share a byte-rate limit across workers without blocking the event loop."""
    def __init__(self, bytes_per_second, *, clock=time.monotonic, sleep=asyncio.sleep, check=None):
        self.rate = max(0, int(bytes_per_second))
        self.clock = clock
        self.sleep = sleep
        self.next_time = clock()
        self.lock = asyncio.Lock()
        self.check = check

    async def acquire(self, byte_count):
        if self.rate <= 0 or byte_count <= 0:
            return
        async with self.lock:
            now = self.clock()
            self.next_time = max(now, self.next_time) + byte_count / self.rate
            delay = self.next_time - now
            while delay > 0:
                await self.sleep(min(delay, 0.25))
                if self.check:
                    self.check()
                delay = self.next_time - self.clock()


async def download_telegram_media(client, message, temp_path: Path, expected_size: int, progress_callback, telemetry=None, preserve_resume=False):
    """Bounded parallel MTProto ranges, persistent resume and safe fallback.

    Each section uses a positional write. We only persist a completed section
    after it is fully written and locally checksummed. On resume we re-hash
    every claimed section, preventing truncated/stale sparse files being sent
    to the extraction step. Telegram/Telethon handles CDN protocol details.
    """
    temp_path = Path(temp_path)
    expected_size = int(expected_size or 0)
    rate = 0
    connections = 4
    mode = download_mode()
    mode_callback = getattr(telemetry, "mode", None)
    if callable(mode_callback):
        mode_callback(mode)
    if mode == "custom":
        try:
            prefs = json.loads((APP_DIR / "vault-preferences.json").read_text(encoding="utf-8"))
            rate = max(0, min(int(prefs.get("download_limit_kib", 0)), 1048576)) * 1024
            connections = max(1, min(int(prefs.get("download_connections", 4)), 8))
        except (OSError, ValueError, TypeError, AttributeError):
            pass
    limiter = DownloadRateLimiter(rate)
    if rate and expected_size <= 0:
        raise RuntimeError("No se conoce el tamaño del archivo; no se puede aplicar el límite de velocidad.")
    state_path = download_identity_path(temp_path, "resume")
    legacy_state = temp_path.with_name(temp_path.name + ".state.json")
    if not state_path.exists() and legacy_state.is_file():
        try:
            os.replace(legacy_state, state_path)
        except OSError:
            pass
    if ((expected_size < TELEGRAM_PARALLEL_MIN_BYTES and not rate) or
            not getattr(message, "document", None) or
            not callable(getattr(client, "iter_download", None))):
        if rate:
            raise RuntimeError("No se puede aplicar el límite de velocidad a este archivo de Telegram.")
        # Small files have no advantage from extra MTProto handshakes.
        if telemetry:
            telemetry(1)
        try:
            await client.download_media(message, file=str(temp_path), progress_callback=progress_callback)
        finally:
            if telemetry:
                telemetry(0)
        if expected_size and temp_path.stat().st_size != expected_size:
            raise IOError("Telegram devolvió un archivo con tamaño distinto al esperado")
        write_telegram_diagnostic({
            "backend": "Telethon estándar", "cryptg": _telegram_crypto_status(),
            "size_mib": round(expected_size / 1048576, 2), "workers": 1,
            "resumed_ranges": 0, "fallback": "no", "error_type": "",
        })
        return

    identity = _telegram_resume_identity(message, expected_size)
    section_bytes = (2 * 1024 * 1024 if expected_size < 16 * 1024 * 1024 else TELEGRAM_RANGE_BYTES)
    identity["section_bytes"] = section_bytes
    sizes = [min(section_bytes, expected_size - off)
             for off in range(0, expected_size, section_bytes)]
    verifying = getattr(progress_callback, "verifying", None)
    if temp_path.is_file() and state_path.is_file() and callable(verifying):
        verifying()
    # Rechecking tens of gigabytes can take minutes on an HDD. Keep the
    # Telegram event loop responsive while maintaining the full hash check.
    cancel_check = getattr(progress_callback, "cancel_check", None)
    resumed = await asyncio.to_thread(_telegram_load_resume, temp_path, state_path, identity, sizes, cancel_check)
    # If there is no VALID resume map, reset the sparse file. A .part of the
    # correct length alone is never considered a completed download.
    saved_identity, saved_partial = _telegram_partial_blocks.pop(str(temp_path), (None, {}))
    partial = {}
    if not resumed:
        state_path.unlink(missing_ok=True)
        with temp_path.open("wb") as f:
            f.truncate(expected_size)
    elif saved_identity == identity:
        for index, (done, digest) in saved_partial.items():
            if index not in resumed and await asyncio.to_thread(
                    _telegram_local_digest, temp_path, index * section_bytes, done, cancel_check) == digest.hexdigest():
                partial[index] = (done, digest)
    count = len(sizes)
    completed = dict(resumed)
    complete_bytes = sum(sizes[i] for i in completed)
    inflight = {}
    progress_callback(complete_bytes + sum(done for done, _ in partial.values()), expected_size)
    missing = asyncio.Queue()
    for i in range(count):
        if i not in completed:
            missing.put_nowait(i)
    def report_pending():
        callback = getattr(telemetry, "pending", None)
        if callable(callback):
            callback(missing.qsize())
    report_pending()
    if missing.empty():
        if not preserve_resume:
            state_path.unlink(missing_ok=True)
        return

    concurrency = min(connections if mode == "custom" else _telegram_worker_count(expected_size), missing.qsize())
    if _telegram_worker_override.get() == 1:
        concurrency = 1
    extras = []
    actual_telethon = (hasattr(client, "session") and hasattr(client, "api_id")
                       and hasattr(client, "api_hash"))
    use_pipeline = expected_size >= TELEGRAM_PIPELINE_MIN_BYTES
    turbo = mode != "normal" and bool(os.getenv("CONNECTEL_EXECUTABLE"))
    if actual_telethon and not use_pipeline and not turbo:
        # Clones genuinely use independent MTProto TCP connections. Failure to
        # create extra clients is not fatal; keep the authorized main session.
        extras = [c for c in await asyncio.gather(
            *(_telegram_extra_client(client) for _ in range(concurrency - 1))
        ) if c is not None]
    # Fakes permit sharing the mock client, but real users do not get multiple
    # illusory lanes on a single TCP connection when clones are unavailable.
    if actual_telethon:
        worker_clients = [client] + extras
    else:
        worker_clients = [client] * concurrency
    speed_started = time.monotonic()
    last_report = 0.0
    fallback_used = False
    active_clients = {}
    peak_connections = 0
    pending_reads = 0
    write_seconds = 0.0
    hash_seconds = 0.0
    received_bytes = 0

    def received():
        return min(expected_size, complete_bytes + sum(inflight.values()) + sum(done for done, _ in partial.values()))

    def report(force=False):
        nonlocal last_report
        # UI/status locks are expensive at 512 KiB/request. Keep 4 Hz updates.
        now = time.monotonic()
        if not force and now - last_report < 0.25:
            return
        last_report = now
        progress_callback(received(), expected_size)
        reads = getattr(telemetry, "reads", None)
        if callable(reads):
            reads(pending_reads)

    limiter.check = lambda: report(force=True)

    async def worker(worker_client, wanted=None):
        nonlocal complete_bytes, peak_connections, write_seconds, hash_seconds, pending_reads, received_bytes
        with temp_path.open("r+b", buffering=0) as fd:
            while not missing.empty() and (wanted is None or wanted()):
                try:
                    index = missing.get_nowait()
                    report_pending()
                except asyncio.QueueEmpty:
                    return
                offset = index * section_bytes
                # Continue a block that was interrupted half way.
                inflight[index], h = partial.pop(index, None) or (0, hashlib.sha256())
                remaining = sizes[index] - inflight[index]
                client_key = id(worker_client)
                active_clients[client_key] = active_clients.get(client_key, 0) + 1
                peak_connections = max(peak_connections, len(active_clients))
                if telemetry:
                    telemetry(len(active_clients))
                try:
                    stream = worker_client.iter_download(
                        message, offset=offset + inflight[index], stride=TELEGRAM_CHUNK_BYTES,
                        request_size=TELEGRAM_CHUNK_BYTES, chunk_size=TELEGRAM_CHUNK_BYTES,
                        file_size=expected_size,
                        limit=(remaining + TELEGRAM_CHUNK_BYTES - 1) // TELEGRAM_CHUNK_BYTES,
                    )
                    try:
                        iterator = stream.__aiter__()
                        while remaining:
                            pending_reads += 1
                            try:
                                chunk = await iterator.__anext__()
                            except StopAsyncIteration:
                                break
                            finally:
                                pending_reads -= 1
                            if remaining == 0:
                                break
                            if not chunk or len(chunk) > remaining:
                                raise IOError(f"Bloque incorrecto recibido de Telegram en offset {offset}")
                            await limiter.acquire(len(chunk))
                            operation_start = time.perf_counter()
                            fd.seek(offset + inflight[index])
                            written = fd.write(chunk)
                            write_seconds += time.perf_counter() - operation_start
                            if written != len(chunk):
                                raise IOError("Escritura incompleta en disco")
                            operation_start = time.perf_counter()
                            h.update(chunk)
                            hash_seconds += time.perf_counter() - operation_start
                            inflight[index] += len(chunk)
                            remaining -= len(chunk)
                            received_bytes += len(chunk)
                            report()
                            if remaining == 0:
                                break
                    finally:
                        # Telethon iter_download is a RequestIter, not an async
                        # generator. Exiting async-for early does NOT return an
                        # exported DC sender automatically; close it explicitly.
                        closer = getattr(stream, "close", None) or getattr(stream, "aclose", None)
                        if callable(closer):
                            result = closer()
                            if asyncio.iscoroutine(result):
                                await result
                    if remaining:
                        raise IOError(f"Telegram finalizó antes de completar el rango {index}")
                    # Durable local range marker; the on-resume hash validation
                    # detects interrupted/stale data and re-downloads that range.
                    completed[index] = h.hexdigest()
                    complete_bytes += sizes[index]
                    inflight.pop(index, None)
                    _telegram_save_resume(state_path, identity, completed)
                    report()
                except BaseException:
                    done = inflight.pop(index, 0)
                    if index not in completed and 0 < done < sizes[index] and done % TELEGRAM_CHUNK_BYTES == 0:
                        partial[index] = (done, h)
                    raise
                finally:
                    active_clients[client_key] -= 1
                    if active_clients[client_key] == 0:
                        del active_clients[client_key]
                    if telemetry:
                        telemetry(len(active_clients))
                    missing.task_done()

    # Interleave ranges on each existing connection so it can keep transferring
    # while an individual MTProto request is waiting on the round trip.
    lane_count = min(missing.qsize(), 1 if concurrency == 1 else len(worker_clients) * 4) if use_pipeline else len(worker_clients)
    tasks = []
    controller = None
    try:
        if turbo and concurrency > 1:
            controller = await asyncio.create_subprocess_exec(
                os.environ["CONNECTEL_EXECUTABLE"], "--turbo-controller",
                stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.DEVNULL,
                creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
            limit = min(2 if mode == "auto" else TELEGRAM_TURBO_START, concurrency)
            if mode == "custom":
                limit = concurrency
            max_connections = concurrency
            lanes_per_connection = 2 if use_pipeline else 1
            transient_failures = 0
            progress_mark = complete_bytes

            async def controlled(**sample):
                sample.update(enabled=True, maximum=max_connections, start=limit)
                controller.stdin.write((json.dumps(sample) + "\n").encode())
                await controller.stdin.drain()
                response = await asyncio.wait_for(controller.stdout.readline(), timeout=5)
                return max(1, min(max_connections, int(json.loads(response)["limit"])))

            async def open_connection():
                extra = await _telegram_extra_client(client)
                if extra is not None:
                    extras.append(extra)
                    worker_clients.append(extra)

            # Every connection asks for its next block as soon as it finishes
            # one: a slow peer never leaves the others waiting. The controller
            # changes the number of connections while they keep transferring.
            lanes = {}
            openers = set()
            opening = 0
            sample_bytes, sample_started = received_bytes, time.monotonic()
            while lanes or openers or not missing.empty():
                if openers and all(task.done() for task in openers):
                    openers.clear()
                    if len(worker_clients) < opening:
                        max_connections = len(worker_clients)
                requested = min(limit, max_connections)
                if actual_telethon and not openers and len(worker_clients) < requested and not missing.empty():
                    opening = requested
                    openers = {asyncio.create_task(open_connection())
                               for _ in range(requested - len(worker_clients))}
                for slot in range(min(requested, len(worker_clients))):
                    busy = sum(1 for used in lanes.values() if used == slot)
                    for _ in range(min(lanes_per_connection - busy, missing.qsize())):
                        lanes[asyncio.create_task(worker(
                            worker_clients[slot], lambda slot=slot: slot < limit))] = slot
                if missing.empty() and not lanes:
                    break
                tasks = [*lanes, *openers]
                pause = max(0.05, sample_started + TELEGRAM_TURBO_SAMPLE_SECONDS - time.monotonic())
                finished, _ = await asyncio.wait([task for task in tasks if not task.done()] or tasks,
                                                 timeout=pause, return_when=asyncio.FIRST_COMPLETED)
                failure = None
                for task in [task for task in lanes if task.done()]:
                    del lanes[task]
                    if task.cancelled():
                        raise asyncio.CancelledError()
                    exc = task.exception()
                    if exc is None:
                        continue
                    transient = (isinstance(exc, (OSError, asyncio.TimeoutError)) and not _telegram_is_disk_error(exc)
                                 or isinstance(exc, ValueError) and "Request was unsuccessful" in str(exc))
                    if not transient:
                        raise exc
                    failure = failure or exc
                if failure is not None:
                    for task in tasks:
                        task.cancel()
                    await asyncio.gather(*tasks, return_exceptions=True)
                    lanes.clear()
                    openers.clear()
                    if complete_bytes > progress_mark:
                        transient_failures = 0
                    progress_mark = complete_bytes
                    transient_failures += 1
                    if transient_failures > 3:
                        raise failure
                    # A connection that failed may be closed for good: open
                    # new ones instead of failing again with the same.
                    if actual_telethon:
                        broken = extras[:]
                        extras.clear()
                        worker_clients[:] = [client]
                        await asyncio.gather(*(c.disconnect() for c in broken), return_exceptions=True)
                    missing = asyncio.Queue()
                    for index in range(count):
                        if index not in completed:
                            missing.put_nowait(index)
                    report_pending()
                    limit = await controlled(bytes=0, seconds=0, failed=True)
                    for _ in range(2 ** (transient_failures - 1)):
                        progress_callback(received(), expected_size)
                        await asyncio.sleep(1)
                    sample_bytes, sample_started = received_bytes, time.monotonic()
                    continue
                now = time.monotonic()
                if now - sample_started >= TELEGRAM_TURBO_SAMPLE_SECONDS:
                    if not openers:  # Measured with a stable number of connections.
                        limit = await controlled(bytes=received_bytes - sample_bytes,
                                                 seconds=now - sample_started, failed=False)
                    sample_bytes, sample_started = received_bytes, now
            tasks = list(openers)
            for task in tasks:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)
        else:
            tasks = [asyncio.create_task(worker(worker_clients[index % len(worker_clients)]))
                     for index in range(lane_count)]
            await asyncio.gather(*tasks)
    except BaseException as exc:
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
        if isinstance(exc, (*TELEGRAM_TRANSFER_WAIT, *TELEGRAM_REFERENCE_EXPIRED, asyncio.CancelledError, KeyboardInterrupt, SystemExit)):
            raise
        if _telegram_is_disk_error(exc):
            raise
        trace = traceback.extract_tb(exc.__traceback__)
        origin = f" in {trace[-1].name}:{trace[-1].lineno}" if trace else ""
        log("Telegram parallel error; retrying missing ranges on primary connection: " + type(exc).__name__ + origin)
        fallback_used = True
        # A broken additional TCP connection must NOT discard gigabytes of
        # already-validated ranges. Finish incomplete sections on the main
        # connection first, and only then attempt Telethon's serial fallback.
        try:
            missing = asyncio.Queue()
            for index in range(count):
                if index not in completed:
                    missing.put_nowait(index)
            report_pending()
            await worker(client)
        except (*TELEGRAM_TRANSFER_WAIT, *TELEGRAM_REFERENCE_EXPIRED, asyncio.CancelledError, KeyboardInterrupt, SystemExit):
            raise
        except Exception as retry_exc:
            # Keep the verified ranges when the network is unavailable. A
            # whole-file fallback must only run for an explicitly unsupported
            # range API, never for a transient connection failure.
            log("Telegram range recovery interrupted: " + type(retry_exc).__name__)
            if (not completed and not rate and isinstance(retry_exc, RuntimeError) and
                    "no admite las descargas paralelas" in str(retry_exc).casefold()):
                state_path.unlink(missing_ok=True)
                await client.download_media(message, file=str(temp_path), progress_callback=progress_callback)
                if temp_path.stat().st_size != expected_size:
                    raise IOError("Descarga de respaldo incompleta")
                return
            raise
    finally:
        if partial:
            _telegram_partial_blocks[str(temp_path)] = (identity, partial)
        if telemetry:
            telemetry(0)
        if controller:
            controller.stdin.close()
            try:
                await asyncio.wait_for(controller.wait(), timeout=2)
            except asyncio.TimeoutError:
                controller.kill()
                await controller.wait()
        if extras:
            await asyncio.gather(*(c.disconnect() for c in extras), return_exceptions=True)

    if len(completed) != count or temp_path.stat().st_size != expected_size:
        raise IOError("Descarga incompleta; no se publicará el archivo")
    report(force=True)
    if not preserve_resume:
        state_path.unlink(missing_ok=True)
    elapsed = max(0.001, time.monotonic() - speed_started)
    write_telegram_diagnostic({
        "backend": "Telethon MTProto por rangos", "mode": mode, "cryptg": _telegram_crypto_status(),
        "size_mib": round(expected_size / 1048576, 2), "workers": peak_connections,
        "verified_new_mib": round((expected_size - sum(sizes[i] for i in resumed)) / 1048576, 2),
        "resumed_ranges": len(resumed), "fallback": "sí, rangos" if fallback_used else "no",
        "seconds": round(elapsed, 1),
        "write_seconds": round(write_seconds, 3), "hash_seconds": round(hash_seconds, 3),
        "diagnosis": _telegram_transfer_diagnosis(elapsed, write_seconds, hash_seconds),
        "diagnosis_confidence": "limitada" if max(write_seconds, hash_seconds) / elapsed >= 0.25 else "insuficiente",
        "mean_mib_s": round((expected_size - sum(sizes[i] for i in resumed)) / (1048576 * elapsed), 2),
        "error_type": "",
    })
    log(f"Telegram rango MTProto: {expected_size} bytes, {peak_connections} conexiones máximas activas, "
        f"{(expected_size - sum(sizes[i] for i in resumed)) / (1024*1024*elapsed):.2f} MiB/s transferidos, "
        f"{len(resumed)} segmentos reutilizados")


async def retry_telegram_media(client, message, path, size, progress, cancel, sleep=asyncio.sleep, telemetry=None, preserve_resume=False):
    """Retry transient connection errors using the existing verified range map."""
    token = _telegram_worker_override.set(None)
    try:
        return await _retry_telegram_media_inner(client, message, path, size, progress, cancel,
                                                  sleep, telemetry, preserve_resume)
    finally:
        _telegram_worker_override.reset(token)


async def _retry_telegram_media_inner(client, message, path, size, progress, cancel,
                                      sleep, telemetry, preserve_resume):
    attempt = 0
    reference_refreshes = 0
    flood_waits = 0
    while True:
        if cancel.is_set():
            raise asyncio.CancelledError()
        try:
            if preserve_resume:
                return await download_telegram_media(client, message, path, size, progress, telemetry, preserve_resume=True)
            if telemetry is None:
                return await download_telegram_media(client, message, path, size, progress)
            return await download_telegram_media(client, message, path, size, progress, telemetry)
        except TELEGRAM_REFERENCE_EXPIRED:
            reference_refreshes += 1
            peer = getattr(message, "input_chat", None) or getattr(message, "peer_id", None)
            old_document = getattr(getattr(message, "document", None), "id", None)
            if reference_refreshes > 2 or not peer or not old_document or not getattr(message, "id", None):
                raise
            refreshed = await client.get_messages(peer, ids=message.id)
            new_document = getattr(getattr(refreshed, "document", None), "id", None)
            new_size = getattr(getattr(refreshed, "file", None), "size", None)
            if not refreshed or new_document != old_document or int(new_size or 0) != int(size or 0):
                raise RuntimeError("El archivo de Telegram cambió; actualiza la biblioteca antes de reanudar.")
            message = refreshed
        except TELEGRAM_TRANSFER_WAIT as exc:
            seconds = getattr(exc, "seconds", None)
            if not isinstance(seconds, int) or isinstance(seconds, bool) or seconds <= 0:
                raise
            flood_waits += 1
            _telegram_worker_override.set(1)
            if flood_waits >= 3:
                raise RuntimeError("Telegram sigue limitando esta cuenta. Se han conservado los bloques descargados; inténtalo más tarde.") from exc
            waiting = getattr(progress, "waiting", None)
            if callable(waiting):
                waiting(seconds)
            # Telegram's wait is mandatory. Remain cancellable without
            # retrying before the server-provided interval has elapsed.
            for _ in range(seconds):
                if cancel.is_set():
                    raise asyncio.CancelledError()
                await sleep(1)
        except (OSError, asyncio.TimeoutError, ConnectionError, ValueError) as exc:
            telegram_request_error = (isinstance(exc, ValueError) and
                                      "Request was unsuccessful" in str(exc))
            if isinstance(exc, ValueError) and not telegram_request_error:
                raise
            network_error = (telegram_request_error or isinstance(exc, (ConnectionError, asyncio.TimeoutError)) or
                             getattr(exc, "errno", None) in {
                                 errno.ENETDOWN, errno.ENETUNREACH, errno.EHOSTUNREACH,
                                 errno.ECONNABORTED, errno.ECONNRESET, errno.ECONNREFUSED,
                                 errno.ETIMEDOUT, errno.EPIPE,
                             })
            if not network_error and (attempt >= 3 or _telegram_is_disk_error(exc)):
                raise
            delay = 2 ** min(attempt, 5)
            waiting = getattr(progress, "network_waiting", None)
            if network_error and callable(waiting):
                waiting(delay)
            # Keep waiting for a real connection failure; disk and permission
            # errors remain bounded rather than masquerading as an outage.
            for _ in range(delay):
                if cancel.is_set():
                    raise asyncio.CancelledError()
                await sleep(1)
            attempt = min(attempt + 1, 5)


class TelegramBackend:
    def __init__(self):
        self.loop = asyncio.new_event_loop()
        self.thread = threading.Thread(target=self._loop_main, name="telegram-backend", daemon=True)
        self.ready = threading.Event()
        self.client = None
        self.entity = None
        self.dialog = None
        self.topic_id = None
        self.topic_name = ""
        self.me = None
        self.state_lock = threading.RLock()
        self.state = "starting"
        self.error = None
        self.items = []
        self._game_files = None
        self.item_by_id = {}
        self.telegram_messages = {}
        self.game_summaries = {}
        self.scanning = False
        self.scanned_messages = 0
        self.chat_count = 0
        self.library_generation = 0
        self.jobs = {}
        self.download_cancel_events = {}
        self.pending_downloads_path = APP_DIR / "pending-downloads.json"
        self.pending_downloads = self._load_pending_downloads()
        self.qr_login = None
        self.qr_task = None
        self.qr_svg = None
        self.qr_state = None
        self.phone_login_state = ""
        self.phone_code_hash = None
        self.phone_login_number = None
        self.scan_task = None
        self.telegram_connect_lock = asyncio.Lock()
        self.native_pairing_state = ""
        self.native_pairing_qr = []
        self.native_pairing_link = ""
        self.native_pairing_error = ""
        self.native_pairing_password = queue.Queue(maxsize=1)
        self.telegram_handler_client = None
        self.telegram_event_builder = None
        self.config = load_config()
        cached_providers = load_provider_cache()
        self.provider_games = {
            "steam": list(cached_providers.get("steam") or []),
            "epic": list(cached_providers.get("epic") or []),
            "ubisoft": list(cached_providers.get("ubisoft") or []),
            "ea": [],  # installed presence must be freshly validated each run
            "microsoft": [],
            "minecraft": [],
        }
        self.provider_messages = dict(cached_providers.get("messages") or {})
        self.provider_syncing = False
        self.provider_watches = set()
        self.ea_sync_lock = threading.Lock()
        self.provider_signatures = {}
        self.provider_last_sync = {"steam": 0.0, "epic": 0.0, "ubisoft": 0.0, "ea": 0.0}
        self.auto_sync_enabled = True
        self.steam_connected = bool(find_steam_dir())
        self.epic_connected = bool(load_epic_session().get("refresh_token"))
        self.server_port = None
        self.steam_auth_pending = False
        self.epic_auth_pending = False
        self.thread.start()
        self.ready.wait(10)
        self.submit(self.initialize())
        threading.Thread(target=self.refresh_providers, name="game-providers", daemon=True).start()
        threading.Thread(target=self._auto_sync_loop, name="library-auto-sync", daemon=True).start()

    def _loop_main(self):
        asyncio.set_event_loop(self.loop)
        self.ready.set()
        self.loop.run_forever()
        pending = asyncio.all_tasks(self.loop)
        for task in pending:
            task.cancel()
        if pending:
            self.loop.run_until_complete(asyncio.gather(*pending, return_exceptions=True))
        self.loop.close()

    def _load_pending_downloads(self):
        try:
            data = json.loads(self.pending_downloads_path.read_text(encoding="utf-8"))
            if isinstance(data, dict) and data.get("version") == 1 and isinstance(data.get("jobs"), list):
                return data["jobs"]
        except (OSError, ValueError):
            pass
        return []

    def _save_pending_downloads(self):
        _atomic_write_json(self.pending_downloads_path, {"version": 1, "jobs": self.pending_downloads})

    async def _resume_pending_downloads(self):
        if not getattr(self, "pending_downloads", None):
            return
        if not self.entity or not self.client or not self.client.is_connected():
            return
        chat_id = str(getattr(self.entity, "id", ""))
        account_id = str(getattr(self.me, "id", ""))
        topic = self.topic_id
        for saved in list(self.pending_downloads):
            if not account_id or not isinstance(saved, dict) or saved.get("account_id") != account_id or saved.get("chat_id") != chat_id or saved.get("topic") != topic:
                continue
            ids = saved.get("ids")
            if not isinstance(ids, list) or not ids or any(not isinstance(i, int) or i <= 0 for i in ids):
                continue
            with self.state_lock:
                available = all(i in self.item_by_id for i in ids)
                documents = [str(getattr(getattr(self.telegram_messages.get(i), "document", None), "id", "")) for i in ids]
                available = available and all(documents) and saved.get("documents") == documents
            if available:
                if saved.get("paused") is True:
                    with self.state_lock:
                        if any(job.get("pending_record") is saved for job in self.jobs.values()):
                            continue
                        job_id = uuid.uuid4().hex[:12]
                        self.jobs[job_id] = {"id": job_id, "status": "paused", "current": 0,
                            "total": len(ids), "percent": 0, "name": "Descarga pausada",
                            "error": None, "folder": saved.get("folder"), "ids": ids,
                            "game": self._game_for_file_locked(ids[0]),
                            "speed_mbps": 0, "created_at": time.time(), "pending_record": saved}
                        self.download_cancel_events[job_id] = threading.Event()
                else:
                    await self.start_download(ids, recovered=saved)

    def submit(self, coro):
        return asyncio.run_coroutine_threadsafe(coro, self.loop)

    async def initialize(self):
        if "telegram" not in enabled_vault_sources():
            with self.state_lock:
                self.state = "telegram_disabled"
            return
        try:
            api_id = self.config.get("api_id")
            api_hash = self.config.get("api_hash")
            if not api_id or not api_hash:
                with self.state_lock:
                    self.state = "needs_credentials"
                return
            with self.state_lock:
                self.state = "connecting"
                self.error = None
            await self._create_client(int(api_id), str(api_hash))
            try:
                authorized = await asyncio.wait_for(self.client.is_user_authorized(), timeout=15)
            except asyncio.TimeoutError as exc:
                raise RuntimeError("Telegram conectó, pero no respondió a la comprobación de sesión en 15 segundos.") from exc
            if authorized:
                await self._on_authorized()
            else:
                with self.state_lock:
                    self.state = "needs_login"
                    self.error = None
        except Exception as exc:
            log(traceback.format_exc())
            # Telegram is only one source in the unified library. A temporary Telegram
            # failure must not block Steam/Epic/Ubisoft or cached provider games.
            with self.state_lock:
                self.state = "ready"
                self.error = f"Telegram sin conexión: {friendly_exception(exc)}"
                self.library_generation += 1

    async def retry_initialize(self, clear_chat=False):
        async with self.telegram_connect_lock:
            await self._retry_initialize(clear_chat)

    async def _retry_initialize(self, clear_chat=False):
        await self._clear_telegram_source()
        with self.state_lock:
            # Keep the unified library usable while Telegram reconnects.
            self.error = "Reconectando Telegram…"
        try:
            api_id = self.config.get("api_id")
            api_hash = self.config.get("api_hash")
            if not api_id or not api_hash:
                with self.state_lock:
                    self.state = "needs_credentials"
                    self.error = None
                return

            # Recreate the Telethon client instead of reusing a half-open connection.
            # This clears stale sender/request state after a network timeout.
            await self._create_client(int(api_id), str(api_hash))
            try:
                authorized = await asyncio.wait_for(self.client.is_user_authorized(), timeout=15)
            except asyncio.TimeoutError as exc:
                raise RuntimeError("Telegram conectó, pero no respondió a la comprobación de sesión en 15 segundos.") from exc
            if not authorized:
                with self.state_lock:
                    self.state = "needs_login"
                    self.error = None
                return
            await self._on_authorized()
        except Exception as exc:
            log(traceback.format_exc())
            with self.state_lock:
                # Do not lock the whole launcher behind Telegram.
                self.state = "ready"
                self.error = f"Telegram sigue sin responder: {friendly_exception(exc)}"
                self.library_generation += 1

    async def _create_client(self, api_id, api_hash):
        if self.client:
            try:
                await self.client.disconnect()
            except Exception:
                pass
        self.client = TelegramClient(str(SESSION_PATH), api_id, api_hash, connection_retries=2, retry_delay=1, request_retries=2)
        try:
            await asyncio.wait_for(self.client.connect(), timeout=15)
        except asyncio.TimeoutError as exc:
            raise RuntimeError("Telegram no respondió al conectar en 15 segundos.") from exc

    async def save_credentials(self, api_id, api_hash, phone=""):
        api_id = int(str(api_id).strip())
        api_hash = str(api_hash).strip()
        if len(api_hash) < 16:
            raise ValueError("El api_hash no parece válido.")
        self.config = dict(self.config, api_id=api_id, api_hash=api_hash, phone=str(phone or "").strip())
        save_config(self.config)
        await self._create_client(api_id, api_hash)
        if await asyncio.wait_for(self.client.is_user_authorized(), timeout=10):
            await self._on_authorized()
        else:
            with self.state_lock:
                self.state = "needs_login"
                self.error = None
        return True

    async def start_qr(self):
        if not self.client:
            raise RuntimeError("Primero configura api_id y api_hash.")
        self.phone_login_state = ""
        self.phone_code_hash = None
        self.phone_login_number = None
        if await self.client.is_user_authorized():
            await self._on_authorized()
            return {"authorized": True}
        if self.qr_task and not self.qr_task.done():
            self.qr_task.cancel()
        self.qr_login = await self.client.qr_login()
        self.qr_svg = None  # El cliente nativo usa la matriz QR, no SVG
        self.qr_state = "waiting"
        self.qr_task = asyncio.create_task(self._wait_qr())
        qr = qrcode.QRCode(version=None, error_correction=qrcode.constants.ERROR_CORRECT_M, box_size=1, border=2)
        qr.add_data(self.qr_login.url)
        qr.make(fit=True)
        matrix = ["".join("1" if cell else "0" for cell in row) for row in qr.get_matrix()]
        return {"authorized": False, "matrix": matrix}

    async def request_phone_code(self, phone):
        """Begin Telethon's standard phone/code login without storing credentials."""
        if not self.client:
            raise RuntimeError("Primero configura API ID y API Hash.")
        phone = str(phone or "").strip()
        if not phone or not phone.startswith("+") or not phone[1:].replace(" ", "").replace("-", "").isdigit():
            raise ValueError("Introduce el número en formato internacional, por ejemplo +34123456789.")
        if self.qr_task and not self.qr_task.done():
            self.qr_task.cancel()
        self.qr_login = None
        self.qr_state = None
        if await self.client.is_user_authorized():
            await self._on_authorized()
            return True
        try:
            sent = await self.client.send_code_request(phone)
        except Exception as exc:
            # Telethon RPC errors can echo request data; never return or log those strings.
            kind = type(exc).__name__
            if "PhoneNumberInvalid" in kind:
                message = "El número no es válido. Usa el formato internacional, por ejemplo +34123456789."
            elif "Flood" in kind or "TooFresh" in kind:
                message = "Telegram ha limitado temporalmente los intentos. Espera un poco y vuelve a probar."
            else:
                message = "Telegram no pudo iniciar el acceso con ese número. Comprueba los datos y vuelve a intentarlo."
            raise RuntimeError(message) from None
        self.phone_login_number = phone
        self.phone_code_hash = getattr(sent, "phone_code_hash", None)
        if not self.phone_code_hash:
            # Some Telethon versions may authorize directly through a future token.
            if await self.client.is_user_authorized():
                await self._on_authorized()
                return True
            raise RuntimeError("Telegram no devolvió un código de acceso. Prueba de nuevo más tarde.")
        self.phone_login_state = "code"
        with self.state_lock:
            self.qr_state = None
            self.error = None
        return True

    async def submit_phone_code(self, code):
        code = str(code or "").strip().replace(" ", "")
        if not self.client or not self.phone_login_number or not self.phone_code_hash:
            raise RuntimeError("Solicita primero un código de Telegram.")
        if not code:
            raise ValueError("Introduce el código recibido de Telegram.")
        try:
            await self.client.sign_in(
                phone=self.phone_login_number,
                code=code,
                phone_code_hash=self.phone_code_hash,
            )
        except errors.SessionPasswordNeededError:
            self.phone_login_state = "password"
            return True
        except errors.PhoneCodeInvalidError as exc:
            raise ValueError("El código de Telegram no es correcto.") from exc
        except errors.PhoneCodeExpiredError as exc:
            self.phone_login_state = ""
            self.phone_code_hash = None
            raise ValueError("El código ha caducado. Solicita uno nuevo.") from exc
        self.phone_login_state = ""
        self.phone_code_hash = None
        self.phone_login_number = None
        await self._on_authorized()
        return True

    def start_native_pairing(self):
        from tdlib_download import TdlibClient, TdlibError

        account_id = getattr(self.me, "id", None)
        local = os.getenv("LOCALAPPDATA")
        dll = Path(__file__).with_name("tdjson.dll")
        if not account_id or not local or not dll.is_file():
            raise RuntimeError("Conecta primero tu cuenta de Telegram en Vault.")
        directory = Path(local) / APP_NAME / "tdlib"
        api_id, api_hash = self.config.get("api_id"), self.config.get("api_hash")
        with self.state_lock:
            if self.native_pairing_state in {"starting", "qr", "password"}:
                return
            self.native_pairing_state = "starting"
            self.native_pairing_qr = []
            self.native_pairing_link = ""
            self.native_pairing_error = ""
            self.native_pairing_password = queue.Queue(maxsize=1)

        def pair():
            native = None
            with _TDLIB_DOWNLOAD_LOCK:
                try:
                    directory.mkdir(parents=True, exist_ok=True)
                    key_file = directory / "database-key.dat"
                    if not key_file.is_file():
                        key_file.write_bytes(dpapi_protect(secrets.token_bytes(32)))
                    native = TdlibClient(dll, directory, api_id, api_hash, dpapi_unprotect(key_file.read_bytes()))

                    def on_state(state, link):
                        if state == "ready":
                            return
                        matrix = []
                        if state == "qr":
                            qr = qrcode.QRCode(border=2)
                            qr.add_data(link)
                            matrix = ["".join("1" if cell else "0" for cell in row) for row in qr.get_matrix()]
                        with self.state_lock:
                            self.native_pairing_state = state
                            self.native_pairing_qr = matrix
                            self.native_pairing_link = link if state == "qr" else ""
                        if state == "password":
                            for attempt in range(3):
                                password = self.native_pairing_password.get(timeout=90)
                                try:
                                    native.request("checkAuthenticationPassword", password=password)
                                    return
                                except TdlibError as exc:
                                    if exc.code != 400 or attempt == 2:
                                        raise
                                    with self.state_lock:
                                        self.native_pairing_error = "Telegram no aceptó esa contraseña."

                    native.authorize(on_state)
                    if native.request("getMe", timeout=5).get("id") != account_id:
                        raise RuntimeError("El código se escaneó con otra cuenta de Telegram.")
                    (directory / "linked").write_bytes(b"")
                    with self.state_lock:
                        self.native_pairing_state = "ready"
                        self.native_pairing_error = ""
                        self.native_pairing_qr = []
                        self.native_pairing_link = ""
                except Exception as exc:
                    with self.state_lock:
                        self.native_pairing_state = "error"
                        self.native_pairing_error = friendly_exception(exc)
                        self.native_pairing_qr = []
                        self.native_pairing_link = ""
                finally:
                    if native is not None:
                        native.close()

        threading.Thread(target=pair, name="telegram-native-pairing", daemon=True).start()

    async def confirm_native_pairing(self):
        from telethon.tl.functions.auth import AcceptLoginTokenRequest

        with self.state_lock:
            link = self.native_pairing_link
        uri = urlparse(link)
        if (uri.scheme, uri.netloc) != ("tg", "login"):
            return
        try:
            encoded = parse_qs(uri.query)["token"][0]
            token = base64.urlsafe_b64decode(encoded + "=" * (-len(encoded) % 4))
            await self.client(AcceptLoginTokenRequest(token))
        except Exception:
            with self.state_lock:
                self.native_pairing_error = "Telegram no pudo confirmar en este PC. Puedes usar el QR del móvil."

    def submit_native_password(self, password):
        with self.state_lock:
            if self.native_pairing_state != "password" or not isinstance(password, str) or not password:
                raise ValueError("Telegram no está esperando una contraseña.")
            try:
                self.native_pairing_password.put_nowait(password)
            except queue.Full as exc:
                raise RuntimeError("Telegram aún está comprobando la contraseña anterior.") from exc

    async def _wait_qr(self):
        try:
            await self.qr_login.wait()
            self.qr_state = "authorized"
            await self._on_authorized()
        except asyncio.TimeoutError:
            self.qr_state = "expired"
        except errors.SessionPasswordNeededError:
            self.qr_state = "needs_password"
        except Exception as exc:
            self.qr_state = "error"
            self.error = f"QR: {type(exc).__name__}: {exc}"
            log(traceback.format_exc())

    async def submit_password(self, password):
        if not self.client:
            raise RuntimeError("No hay cliente conectado.")
        try:
            await self.client.sign_in(password=str(password))
        except errors.PasswordHashInvalidError as exc:
            raise ValueError("La contraseña de verificación en dos pasos es incorrecta.") from exc
        self.phone_login_state = ""
        self.phone_code_hash = None
        self.phone_login_number = None
        await self._on_authorized()
        return True

    async def _on_authorized(self):
        with self.state_lock:
            self.state = "locating_chat"
            self.error = None
        try:
            self.me = await asyncio.wait_for(self.client.get_me(), timeout=15)
            await self._select_chat_automatically()
        except asyncio.TimeoutError as exc:
            raise RuntimeError("Telegram tardó demasiado en abrir la cuenta (15 segundos).") from exc

    def telegram_source_preferences(self):
        chat = self.config.get("source_chat") or DEFAULT_TELEGRAM_CHAT
        topic = self.config.get("source_topic")
        if topic is None:
            topic = DEFAULT_TELEGRAM_TOPIC if (
                telegram_public_username(chat) == telegram_public_username(DEFAULT_TELEGRAM_CHAT)
            ) else ""
        return chat, topic

    async def _clear_telegram_source(self):
        with self.state_lock:
            if any(job.get("status") in {"queued", "downloading", "extracting"} for job in self.jobs.values()):
                raise RuntimeError("Espera a que termine la descarga antes de cambiar el origen de Telegram.")
            self.dialog = self.entity = None
            self.topic_id = None
            self.topic_name = ""
        if self.telegram_handler_client and self.telegram_event_builder is not None:
            self.telegram_handler_client.remove_event_handler(self._on_new_telegram_message, self.telegram_event_builder)
            self.telegram_handler_client = self.telegram_event_builder = None
        if self.scan_task and not self.scan_task.done():
            self.scan_task.cancel()
            try:
                await self.scan_task
            except asyncio.CancelledError:
                pass
        with self.state_lock:
            self.items = []
            self._game_files = None
            self.item_by_id = {}
            self.telegram_messages = {}
            self.game_summaries = {}
            self.scanned_messages = 0
            self.library_generation += 1

    async def configure_telegram_source(self, chat, topic):
        chat = str(chat or "").strip()
        topic = str(topic or "").strip()
        if not normalize_text(chat) or len(chat) > 200 or len(topic) > 200 or (topic and not normalize_text(topic)):
            raise ValueError("Introduce un nombre de chat y, si corresponde, un nombre de tema válidos.")
        async with self.telegram_connect_lock:
            await self._clear_telegram_source()
            config = dict(self.config, source_chat=chat, source_topic=topic)
            config.pop("target_chat_id", None)
            config.pop("target_chat_name", None)
            save_config(config)
            self.config = config
            self.state = "locating_chat"
            self.error = None
            asyncio.create_task(self._resolve_configured_source())
        return True

    async def _resolve_configured_source(self):
        async with self.telegram_connect_lock:
            if self.me and self.client and self.client.is_connected():
                try:
                    await self._select_chat_automatically()
                except Exception as exc:
                    with self.state_lock:
                        self.state = "no_chat"
                        self.error = friendly_exception(exc)
            else:
                await self._retry_initialize()

    async def _select_chat_automatically(self):
        chat, topic = self.telegram_source_preferences()
        selector = normalize_text(chat)
        if not selector:
            with self.state_lock:
                self.state = "no_chat"
                self.error = "Elige el chat y el tema de Telegram en Ajustes."
            return
        with self.state_lock:
            self.state = "locating_chat"
            self.error = None
        matches = []
        public_username = telegram_public_username(chat)
        if public_username:
            # Resolve public links directly instead of requiring the account to
            # have joined the channel or for it to appear in the dialog list.
            entity = await asyncio.wait_for(self.client.get_entity(public_username), timeout=20)
            title = getattr(entity, "title", "")
            if not title:
                raise ValueError("El enlace de Telegram no apunta a un grupo o canal público.")
            is_channel = bool(getattr(entity, "broadcast", False))
            is_group = bool(getattr(entity, "megagroup", False) or
                            (getattr(entity, "participants_count", None) is not None and not is_channel))
            dialog = SimpleNamespace(name=title, entity=entity, is_channel=is_channel,
                                     is_group=is_group, is_user=False)
            candidates = [dialog]
            if not topic:
                matches.append((dialog, None))
            elif getattr(entity, "forum", False):
                from telethon.tl.functions.messages import GetForumTopicsRequest
                request = GetForumTopicsRequest(
                    peer=entity, q=topic, offset_date=None, offset_id=0, offset_topic=0, limit=100,
                )
                result = await asyncio.wait_for(self.client(request), timeout=20)
                for entry in result.topics:
                    if entry.id >= TELEGRAM_GENERAL_TOPIC_ID and normalize_text(getattr(entry, "title", "")) == normalize_text(topic):
                        matches.append((dialog, entry))
        else:
            dialogs = await asyncio.wait_for(self.client.get_dialogs(), timeout=45)
            candidates = [d for d in dialogs if (d.is_group or d.is_channel) and
                          normalize_text(d.name) == selector]
            for dialog in candidates:
                if not topic:
                    if not getattr(dialog.entity, "forum", False):
                        matches.append((dialog, None))
                    continue
                if not getattr(dialog.entity, "forum", False):
                    continue
                from telethon.tl.functions.messages import GetForumTopicsRequest
                request = GetForumTopicsRequest(
                    peer=dialog.entity, q=topic, offset_date=None, offset_id=0, offset_topic=0, limit=100,
                )
                result = await asyncio.wait_for(self.client(request), timeout=20)
                for entry in result.topics:
                    if entry.id >= TELEGRAM_GENERAL_TOPIC_ID and normalize_text(getattr(entry, "title", "")) == normalize_text(topic):
                        matches.append((dialog, entry))

        if len(matches) != 1:
            label = f"{chat} / {topic}" if topic else chat
            if matches:
                error = f"Hay varios resultados para «{label}». Indica un origen con un nombre único."
            else:
                error = f"No encontré «{label}». Comprueba los nombres en Telegram y ajusta el origen."
            with self.state_lock:
                self.state = "no_chat"
                self.error = error
                self.chat_count = len(candidates)
            return
        dialog, entry = matches[0]
        with self.state_lock:
            self.dialog = dialog
            self.entity = dialog.entity
            self.topic_id = int(entry.id) if entry else None
            self.topic_name = entry.title if entry else ""
            self.chat_count = len(candidates)
            self.state = "ready"
        self._bind_telegram_live_updates()
        self._start_scan_task()

    def _in_telegram_topic(self, message):
        topic_id = getattr(self, "topic_id", None)
        if topic_id is None:
            return True
        reply = getattr(message, "reply_to", None)
        if not getattr(reply, "forum_topic", False):
            # Telegram omits forum reply metadata on messages in General.
            return topic_id == TELEGRAM_GENERAL_TOPIC_ID
        root = getattr(reply, "reply_to_top_id", None) or getattr(reply, "reply_to_msg_id", None)
        return root == topic_id

    def _telegram_item_from_message(self, message):
        file_obj = getattr(message, "file", None)
        if not file_obj:
            return None
        ext = extension_for(message)
        mime = getattr(file_obj, "mime_type", None) or mimetypes.guess_type(display_filename(message))[0] or ""
        date = message.date
        if date and date.tzinfo is None:
            date = date.replace(tzinfo=timezone.utc)
        caption = (getattr(message, "message", None) or "")[:500]
        shown_name = display_filename(message)
        game, part = infer_game_group(shown_name, caption)
        album = getattr(message, "grouped_id", None)
        return {
            "id": int(message.id),
            "album_id": str(album) if album else "",
            "caption_title": caption_game_title(caption),
            "name": shown_name,
            "download_name": target_filename(message),
            "extension": ext.lstrip(".").upper() or "FILE",
            "ext": ext,
            "category": media_category(message),
            "mime": mime,
            "size": int(getattr(file_obj, "size", 0) or 0),
            "date": date.isoformat() if date else None,
            "caption": caption,
            "game": game,
            "part": part,
        }

    def _ingest_telegram_items(self, pending_items, bump_generation=False):
        added = []
        with self.state_lock:
            for item in pending_items:
                if not item or item["id"] in self.item_by_id:
                    continue
                self.items.append(item)
                self.item_by_id[item["id"]] = item
                added.append(item)
            if added:
                groups = getattr(self, "_game_files", None)
                if groups is None or any(i.get("album_id") or telegram_volume_info(i.get("name") or "") for i in added):
                    # A new album caption or numbered volume can reclassify old files.
                    groups = {}
                    self.game_summaries = _telegram_rebuild_summaries(self.items, groups)
                    self._game_files = groups
                else:
                    affected = set()
                    for item in added:
                        if item.get("caption_title"):
                            item["game"] = item["caption_title"]
                        game = item.get("game") or "Sin agrupar"
                        groups.setdefault(game, []).append(item)
                        affected.add(game)
                    for game in affected:
                        self.game_summaries[game] = _telegram_game_summary(game, groups[game])
                if bump_generation:
                    self.library_generation += 1
        return len(added)

    async def _on_new_telegram_message(self, event):
        if "telegram" not in enabled_vault_sources():
            return
        """Insert new files from the selected Telegram chat without a manual refresh."""
        try:
            if not self.entity or not self._in_telegram_topic(event.message):
                return
            item = self._telegram_item_from_message(event.message)
            if item and self._ingest_telegram_items([item], bump_generation=True):
                with self.state_lock:
                    self.telegram_messages[int(event.message.id)] = event.message
                    self.scanned_messages += 1
        except Exception:
            log("Telegram live update failed:\n" + traceback.format_exc())

    def _bind_telegram_live_updates(self):
        if not self.client or not self.entity:
            return
        try:
            if self.telegram_handler_client is self.client and self.telegram_event_builder is not None:
                try:
                    self.client.remove_event_handler(self._on_new_telegram_message, self.telegram_event_builder)
                except Exception:
                    pass
            builder = events.NewMessage(chats=self.entity)
            self.client.add_event_handler(self._on_new_telegram_message, builder)
            self.telegram_handler_client = self.client
            self.telegram_event_builder = builder
        except Exception:
            log("Could not bind Telegram live updates:\n" + traceback.format_exc())

    def _start_scan_task(self):
        if "telegram" not in enabled_vault_sources():
            return
        if self.scan_task and not self.scan_task.done():
            return self.scan_task
        self.scan_task = asyncio.create_task(self.scan_library())
        return self.scan_task

    async def scan_library(self):
        if not self.entity:
            return
        with self.state_lock:
            if self.scanning:
                return
            self.scanning = True
            self.scanned_messages = 0
            self.items = []
            self._game_files = None
            self.item_by_id = {}
            self.telegram_messages = {}
            self.game_summaries = {}
            self.library_generation += 1

        try:
            offset_id = 0
            thread = {"reply_to": self.topic_id} if self.topic_id else {}
            # Fetch old history in modest pages. Between pages we deliberately pause
            # so authorization, status polling and UI actions are never starved.
            while True:
                page_count = 0
                last_id = None
                pending_items = []
                cached_messages = {}
                async for message in self.client.iter_messages(self.entity, limit=250, offset_id=offset_id, **thread):
                    page_count += 1
                    last_id = int(message.id)
                    item = self._telegram_item_from_message(message)
                    if item:
                        pending_items.append(item)
                        cached_messages[int(message.id)] = message

                with self.state_lock:
                    self.telegram_messages.update(cached_messages)
                    self.scanned_messages += page_count
                self._ingest_telegram_items(pending_items, bump_generation=False)
                await self._resume_pending_downloads()

                if page_count < 250 or not last_id:
                    break
                offset_id = last_id
                await asyncio.sleep(0.12)
        except asyncio.CancelledError:
            raise
        except errors.FloodWaitError as exc:
            with self.state_lock:
                self.error = f"Telegram pide esperar {exc.seconds} segundos antes de seguir leyendo."
        except Exception as exc:
            log(traceback.format_exc())
            with self.state_lock:
                self.error = f"No se pudo leer el historial: {exc}"
        finally:
            with self.state_lock:
                self.scanning = False

    def _save_provider_cache_locked(self):
        save_provider_cache({
            "steam": self.provider_games.get("steam", []),
            "epic": self.provider_games.get("epic", []),
            "ubisoft": self.provider_games.get("ubisoft", []),
            "ea": self.provider_games.get("ea", []),
            "messages": self.provider_messages,
        })

    def _apply_provider_result(self, source, games, msg):
        """Replace one provider atomically and only bump the UI generation on real data changes."""
        pending_registry = {}
        if source == "ubisoft":
            pending_registry = {str(gid): path for gid, path in ubisoft_installed_games().items()
                                if path and not ubisoft_has_game_executable(path)}
        elif source == "steam":
            steam_dir = find_steam_dir()
            if steam_dir:
                pending_registry = {str(gid): info for gid, info in steam_installed_games(steam_dir).items() if info.get("installing")}
        elif source == "epic":
            pending_registry = {f"{key[0]}:{key[1]}": info for key, info in epic_installed_games(include_incomplete=True).items()
                                if key[0] != "app" and info.get("installing")}
        elif source == "ea":
            with self.state_lock:
                previous_ea = list(self.provider_games.get("ea", []))
            pending_registry = {str(item.get("source_id") or ""): True for item in previous_ea
                                if item.get("install_path") and _ea_has_staged_files(Path(item["install_path"]))}
        with self.state_lock:
            old = self.provider_games.get(source, [])
            if source in {"steam", "epic"}:
                previous = {(str(item.get("account_id") or ""), str(item.get("source_id") or "")): item
                            for item in old if item.get("account_id") and item.get("source_id")}
                games = [dict(item) for item in games]
                for item in games:
                    account = str(item.get("account_id") or "")
                    identity = str(item.get("source_id") or "")
                    prior = previous.get((account, identity)) if account and identity else None
                    prior_minutes = prior.get("playtime_minutes") if prior else None
                    current_minutes = item.get("playtime_minutes")
                    if (current_minutes is None and isinstance(prior_minutes, (int, float))
                            and not isinstance(prior_minutes, bool) and math.isfinite(prior_minutes)
                            and prior_minutes >= 0):
                        item["playtime_minutes"] = prior_minutes
            if source in {"ubisoft", "steam", "epic", "ea"}:
                active_ids = {str(item[1]) for item in getattr(self, "provider_watches", set()) if item[0] == source and item[2] == "install"}
                active_ids.update(pending_registry)
                known_names = {normalize_text(item.get("name") or "") for item in games}
                retained = []
                for item in old:
                    item_id = str(item.get("source_id") or "")
                    if item_id not in active_ids or normalize_text(item.get("name") or "") in known_names:
                        continue
                    entry = dict(item)
                    if item_id in pending_registry:
                        entry["installed"], entry["installing"] = False, True
                        if source == "steam": entry["install_progress"] = pending_registry[item_id].get("install_progress")
                    retained.append(entry)
                if retained:
                    games = list(games) + retained
            changed = old != games
            self.provider_games[source] = games
            self.provider_messages[source] = msg
            self.provider_last_sync[source] = time.monotonic()
            if source == "steam":
                self.steam_connected = bool(find_steam_dir())
            if changed:
                self.library_generation += 1
            return changed

    def refresh_providers(self, sources=None, reason="manual"):
        supported = {"steam", "ubisoft", "epic", "ea", "microsoft", "minecraft"}
        wanted = set(sources or supported).intersection(supported, enabled_vault_sources())
        if not wanted:
            return False
        with self.state_lock:
            if self.provider_syncing:
                return False
            self.provider_syncing = True
        try:
            scanners = {
                "steam": scan_steam_library,
                "ubisoft": scan_ubisoft_library,
                "epic": scan_epic_library,
                "ea": scan_ea_library,
                "microsoft": scan_microsoft_store_library,
                "minecraft": scan_minecraft_launcher_library,
            }
            with ThreadPoolExecutor(max_workers=len(wanted), thread_name_prefix="vault-library") as pool:
                pending = {pool.submit(scanners[source]): source for source in wanted}
                for future in as_completed(pending):
                    source = pending[future]
                    try:
                        games, msg = future.result()
                        self._apply_provider_result(source, games, msg)
                    except Exception as exc:
                        log(f"{source} sync failed ({reason}):\n" + traceback.format_exc())
                        with self.state_lock:
                            self.provider_last_sync[source] = time.monotonic()
                            if source == "epic":
                                self.provider_messages[source] = f"Epic necesita volver a conectarse: {friendly_exception(exc)}"
                            else:
                                self.provider_messages[source] = f"Error al sincronizar: {friendly_exception(exc)}"
            with self.state_lock:
                self._save_provider_cache_locked()
            return True
        finally:
            with self.state_lock:
                self.provider_syncing = False

    def _auto_sync_loop(self):
        """Keep account libraries current without a manual Actualizar press.

        Local launcher metadata is watched every few seconds. Independently, Steam
        (public account library when visible) and Epic are queried online on a
        conservative interval, so purchases made on another device can appear even
        when their desktop launcher has not been opened. Ubisoft's local ownership
        cache is also watched automatically; if Connect syncs it, Vault updates in
        the same cycle without user action.
        """
        time.sleep(10.0)  # let the initial provider scan settle
        for source in ("steam", "epic", "ubisoft", "ea"):
            try:
                self.provider_signatures[source] = provider_local_signature(source)
            except Exception:
                self.provider_signatures[source] = ()

        intervals = {
            "steam": AUTO_STEAM_SYNC_SECONDS,
            "epic": AUTO_EPIC_SYNC_SECONDS,
            "ubisoft": AUTO_UBISOFT_SYNC_SECONDS,
            "ea": 30.0,
            "microsoft": 120.0,
            "minecraft": 120.0,
        }
        while self.auto_sync_enabled:
            time.sleep(AUTO_LOCAL_WATCH_SECONDS)
            with self.state_lock:
                busy = self.provider_syncing
                last_sync = dict(self.provider_last_sync)
            if busy:
                continue

            wanted = set()
            now = time.monotonic()
            for source in ("steam", "ubisoft", "epic", "ea"):
                try:
                    sig = provider_local_signature(source)
                except Exception:
                    continue
                old = self.provider_signatures.get(source)
                if old is None:
                    self.provider_signatures[source] = sig
                elif sig != old:
                    wanted.add(source)

            # Online/account refreshes. Steam's XML account library requires no API
            # key when the user's game details are visible; scan_steam_library falls
            # back to local licence data when they are private. Epic uses the refresh
            # token already stored by Vault.
            for source, interval in intervals.items():
                if now - float(last_sync.get(source, 0.0) or 0.0) >= interval:
                    wanted.add(source)

            if not wanted:
                continue
            if self.refresh_providers(sources=wanted, reason="auto"):
                for source in wanted:
                    try:
                        self.provider_signatures[source] = provider_local_signature(source)
                    except Exception:
                        pass

    def start_provider_refresh(self, pending_only=False):
        sources = None
        if pending_only:
            with self.state_lock:
                sources = {item[0] for item in self.provider_watches}
            if not sources:
                return
        threading.Thread(
            target=lambda: self.refresh_providers(sources=sources, reason="return" if pending_only else "manual"),
            name="game-providers-refresh", daemon=True,
        ).start()

    def start_ea_sync(self):
        if not self.ea_sync_lock.acquire(blocking=False):
            return

        def refresh():
            try:
                titles = _ea_visible_library(navigate=True)
                if titles is None:
                    open_ea_app_library()
                    for _ in range(8):
                        time.sleep(1)
                        titles = _ea_visible_library(navigate=True)
                        if titles is not None:
                            break
                self._apply_provider_result("ea", *scan_ea_library(titles))
            except Exception as exc:
                with self.state_lock:
                    self.provider_messages["ea"] = friendly_exception(exc)
            finally:
                self.ea_sync_lock.release()

        with self.state_lock:
            self.provider_messages["ea"] = "Buscando la biblioteca de EA app…"
        threading.Thread(target=refresh, name="ea-library-sync", daemon=True).start()

    def _set_provider_installed(self, source, source_id, installed, installing=None, progress=None):
        changed = False
        with self.state_lock:
            for game in self.provider_games.get(source, []):
                if str(game.get("source_id")) == str(source_id):
                    if game.get("installed") is not installed:
                        game["installed"] = installed
                        changed = True
                    if installed and game.pop("installing", False):
                        changed = True
                    if installing is not None and bool(game.get("installing")) != installing:
                        game["installing"] = installing
                        changed = True
                    if game.get("install_progress") != progress:
                        game["install_progress"] = progress
                        changed = True
                    break
            if changed:
                self.library_generation += 1
                self._save_provider_cache_locked()
        return changed

    def _watch_provider_state(self, source, source_id, launcher_id, expected, watch_key):
        # Launcher operations are asynchronous. Poll only cheap local metadata so
        # the UI can flip Install/Uninstall without repeatedly hitting store APIs.
        try:
            deadline = time.time() + (24 * 60 * 60 if expected else 15 * 60)
            ea_fallback_at = time.time() + 15.0
            while time.time() < deadline:
                try:
                    if source == "ea":
                        with self.state_lock:
                            game = next((dict(g) for g in self.provider_games.get("ea", [])
                                         if str(g.get("source_id")) == source_id), None)
                        if game is None:
                            return
                        directory = str(game.get("install_path") or "")
                        if directory:
                            folder = Path(directory)
                            staged = _ea_has_staged_files(folder)
                            state = _ea_executable_exists(folder) and not staged
                            self._set_provider_installed(source, source_id, state, staged if expected else None)
                            if state == expected:
                                return
                            if expected and not staged and game.get("content_id") and time.time() >= ea_fallback_at:
                                open_ea_app_library()
                                ea_fallback_at = float("inf")
                        else:
                            # The EA accessibility library exposes titles but no
                            # content ID or install path. Rescan to discover a new
                            # verified installation without inventing its state.
                            games, message = scan_ea_library(_ea_visible_library())
                            self._apply_provider_result("ea", games, message)
                            if any(_ea_title_key(g.get("name")) == _ea_title_key(game.get("name"))
                                   and g.get("installed") for g in games):
                                return
                        time.sleep(5.0)
                        continue
                    items = epic_installed_games(include_incomplete=True) if expected and source == "epic" else None
                    state = (provider_installed_state(source, source_id, launcher_id, items)
                             if items is not None else provider_installed_state(source, source_id, launcher_id))
                    if state is not None:
                        detected, progress = None, None
                        if expected and source == "steam":
                            directory = find_steam_dir()
                            info = steam_installed_games(directory).get(int(source_id)) if directory else None
                            if info: detected, progress = bool(info.get("installing")), info.get("install_progress")
                        elif expected and source == "epic":
                            parts = str(source_id).split(":", 1)
                            info = items.get(tuple(parts)) if len(parts)==2 else None
                            if info is None and launcher_id: info = items.get(("app", launcher_id.rsplit(":",1)[-1]))
                            if info: detected = bool(info.get("installing"))
                        elif expected and source == "ubisoft":
                            entries = ubisoft_installed_games()
                            detected = any(str(raw).isdigit() and int(raw) in entries for raw in (source_id, launcher_id)) and not state
                        self._set_provider_installed(source, source_id, bool(state), detected, progress)
                        if bool(state) == bool(expected):
                            return
                except Exception:
                    log(f"provider state watcher failed for {source}:{source_id}:\n" + traceback.format_exc())
                time.sleep(5.0)
        finally:
            with self.state_lock:
                self.provider_watches.discard(watch_key)

    def provider_action(self, source, source_id, launcher_id, action, game_name=""):
        source = str(source or "").strip().lower()
        source_id = str(source_id or "").strip()
        action = str(action or "").strip().lower()
        if source == "ea" and action == "library":
            return open_ea_app_library()
        if source not in {"steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"} or action not in {"play", "install", "uninstall"}:
            raise ValueError("Acción no compatible con esta plataforma.")
        with self.state_lock:
            game = next((dict(g) for g in self.provider_games.get(source, [])
                         if str(g.get("source_id")) == source_id), None)
        if not game:
            raise ValueError("Este juego ya no está en la biblioteca. Pulsa Actualizar.")
        launcher_id = str(game.get("launcher_id") or source_id)
        if source in {"microsoft", "minecraft"}:
            if action != "play":
                raise ValueError("Gestiona la instalación desde Windows o el launcher.")
            open_packaged_game(launcher_id)
            return {"ok": True, "launched": True, "message": "Abriendo Minecraft Launcher…" if source == "minecraft" and source_id == "java" else "Abriendo el juego…"}
        if source == "ea":
            if action == "install":
                content_id = str(game.get("content_id") or "").strip()
                if content_id and re.fullmatch(r"[A-Za-z0-9._:-]{2,180}", content_id):
                    try:
                        open_launcher_uri("origin2://game/launch?" + urlencode({"offerIds": content_id, "autoDownload": "1"}))
                        message = "EA app ha recibido la orden de instalación."
                    except RuntimeError:
                        open_ea_app_library()
                        message = f"Selecciona {game['name']} en EA app para instalarlo."
                else:
                    open_ea_app_library()
                    message = f"Selecciona {game['name']} en EA app para instalarlo."
                watch_key = (source, source_id, action)
                with self.state_lock:
                    if watch_key not in self.provider_watches:
                        self.provider_watches.add(watch_key)
                        threading.Thread(target=self._watch_provider_state,
                                         args=(source, source_id, launcher_id, True, watch_key),
                                         name="ea-install-watch", daemon=True).start()
                return {"ok": True, "message": message}
            install_path = game.get("install_path")
            if not game.get("installed") or not install_path or not Path(install_path).is_dir():
                raise RuntimeError("La instalación de EA ya no está disponible. Pulsa Actualizar.")
            if action == "play":
                binary = _ea_find_game_executable(install_path)
                if binary is None:
                    raise RuntimeError("No se encontró el ejecutable del juego. Actualiza la biblioteca de EA.")
                if os.name != "nt":
                    raise RuntimeError("Jugar requiere Windows.")
                # The native process starts it so Connectel's backend job cannot
                # terminate the game when the launcher closes after Play.
                launcher = _ea_launcher_path() if not _ea_app_running() else None
                return {"ok": True, "launch_ea_exe": str(binary),
                        "launch_ea_launcher": str(launcher) if launcher else "", "message": "Iniciando el juego…"}
            command = registered_game_uninstaller(game)
            if command:
                shell_execute_command_line(command)
                message = "Continúa con el desinstalador de EA."
            else:
                open_ea_app_library()
                message = f"En EA app, abre Gestionar en {game['name']} y elige Desinstalar."
            # A previously installed title must remain in the library after
            # its folder disappears, even when EA temporarily returns no titles.
            snapshot = APP_DIR / "ea_library_titles.json"
            try:
                titles = json.loads(snapshot.read_text(encoding="utf-8"))
                if not isinstance(titles, list):
                    titles = []
            except (OSError, ValueError):
                titles = []
            if _ea_title_key(game["name"]) not in {_ea_title_key(t) for t in titles if isinstance(t, str)}:
                _atomic_write_json(snapshot, titles + [game["name"]])
            watch_key = (source, source_id, action)
            with self.state_lock:
                if watch_key not in self.provider_watches:
                    self.provider_watches.add(watch_key)
                    threading.Thread(target=self._watch_provider_state,
                                     args=(source, source_id, launcher_id, False, watch_key),
                                     name="ea-uninstall-watch", daemon=True).start()
            return {"ok": True, "message": message}

        # One consistent snapshot prevents repeated disk scans and keeps the
        # installation check, launcher ID and game directory in agreement.
        epic_items = epic_installed_games() if source == "epic" else None
        installed = provider_installed_state(source, source_id, launcher_id, epic_items) if source == "epic" else provider_installed_state(source, source_id, launcher_id)
        if installed is not None:
            self._set_provider_installed(source, source_id, installed)
        if action in {"play", "uninstall"} and installed is not True:
            raise RuntimeError("El launcher no confirma que este juego esté instalado.")
        if action == "install" and installed:
            raise RuntimeError("El juego ya está instalado.")

        if source == "steam":
            steam_dir = find_steam_dir()
            if not steam_dir:
                raise RuntimeError("Steam no está instalado en este equipo.")
            appid = int(source_id)
            if appid < 1:
                raise ValueError("AppID de Steam inválido.")
            if action == "play":
                steam_exe = steam_dir / "steam.exe"
                if not steam_exe.is_file():
                    raise RuntimeError("No se ha encontrado el ejecutable de Steam.")
                # The native UI starts this outside the backend's kill-on-close
                # job, so closing Connectel cannot terminate a newly started Steam.
                return {"ok": True, "launch_steam": str(steam_exe), "steam_appid": str(appid)}
            open_launcher_uri(f"steam://{action}/{appid}")
        elif source == "ubisoft":
            gid = int(launcher_id)
            if gid < 1:
                raise ValueError("ID de Ubisoft inválido.")
            if action == "uninstall":
                command = ubisoft_game_uninstall_command(source_id) or ubisoft_game_uninstall_command(launcher_id)
                if command:
                    shell_execute_command_line(command)
                else:
                    open_launcher_uri(f"uplay://uninstall/{gid}")
            elif action == "install":
                install_id = int(source_id)
                if install_id < 1:
                    raise ValueError("ID de instalación de Ubisoft inválido.")
                open_launcher_uri(f"uplay://install/{install_id}")
            else:
                return {"ok": True, "launch_ubisoft_id": str(gid), "message": "Iniciando el juego…"}
        else:
            if action == "play":
                local = _epic_local_manifest_for(source_id, launcher_id, epic_items)
                return {"ok": True, "launch_epic_uri": epic_game_uri(source_id, launcher_id, action, epic_items),
                        "launch_epic_dir": str((local or {}).get("path") or "")}
            if action == "uninstall":
                command = registered_game_uninstaller(game)
                if command:
                    shell_execute_command_line(command)
                else:
                    open_launcher_uri("com.epicgames.launcher://apps")
            else:
                epic_open_game(source_id, launcher_id, action, epic_items)

        if action != "play":
            watch_key = (source, source_id, action)
            with self.state_lock:
                if watch_key not in self.provider_watches:
                    self.provider_watches.add(watch_key)
                    threading.Thread(
                        target=self._watch_provider_state,
                        args=(source, source_id, launcher_id, action == "install", watch_key),
                        name=f"{source}-{action}-watch", daemon=True,
                    ).start()
        if action == "uninstall" and source == "epic":
            message = "En Epic, abre las opciones del juego y elige Desinstalar."
        else:
            message = f"Orden enviada a {dict(steam='Steam', epic='Epic Games', ubisoft='Ubisoft Connect')[source]}."
        return {"ok": True, "launched": action == "play", "message": message}

    def start_steam_connect(self):
        # Kept only for backwards compatibility with older native UIs. Steam is
        # detected from the installed client automatically; no browser/token step.
        with self.state_lock:
            self.steam_auth_pending = False
            self.steam_connected = bool(find_steam_dir())
            self.provider_messages["steam"] = "Steam se detecta automáticamente desde el cliente instalado."
        self.start_provider_refresh()
        return {"ok": True, "needs_token": False, "message": "Steam se sincroniza automáticamente; no necesitas conectar la cuenta."}

    def complete_steam_auth(self, value):
        # Older v4.6 frontends may still call this endpoint. Ignore the pasted
        # value and use Steam's local licence/cache files instead.
        with self.state_lock:
            self.steam_auth_pending = False
            self.steam_connected = bool(find_steam_dir())
        self.start_provider_refresh()
        return True


    def start_epic_connect(self):
        # Epic validates redirect domains per OAuth client. A localhost callback is
        # rejected for the launcher client, so we intentionally do NOT send a
        # custom redirectUrl. The official endpoint returns JSON containing an
        # authorizationCode; the user pastes that one-time code back into the
        # native app. No password or browser cookie is read by Telegram Vault.
        inner = (
            "https://www.epicgames.com/id/api/redirect?"
            + urlencode({"clientId": EPIC_CLIENT_ID, "responseType": "code"})
        )
        login_url = "https://www.epicgames.com/id/login?" + urlencode({"lang": "es", "redirectUrl": inner})
        with self.state_lock:
            self.epic_auth_pending = True
            self.provider_messages["epic"] = (
                "Epic: copia el valor authorizationCode de la página abierta y pégalo en Connectel."
            )
        if os.name == "nt":
            os.startfile(login_url)  # type: ignore[attr-defined]
        else:
            subprocess.Popen(["xdg-open", login_url])
        return {
            "ok": True,
            "needs_code": True,
            "message": "Epic abierto. Copia authorizationCode y pégalo en la aplicación.",
        }

    @staticmethod
    def _parse_epic_authorization_code(value):
        text = str(value or "").strip()
        if not text:
            raise ValueError("Pega el authorizationCode que muestra Epic Games.")

        # Accept the raw code, the complete JSON response, or a URL containing
        # ?code=... so the user does not have to edit what was copied.
        try:
            obj = json.loads(text)
            if isinstance(obj, dict):
                text = str(obj.get("authorizationCode") or obj.get("code") or "").strip()
        except Exception:
            pass

        if "authorizationCode" in text and ("{" in text or ":" in text):
            m = re.search(r"[\"']?authorizationCode[\"']?\s*[:=]\s*[\"']([^\"'\s,}]+)", text, re.I)
            if m:
                text = m.group(1).strip()

        if "://" in text or "?" in text:
            try:
                parsed = urlparse(text)
                qs = parse_qs(parsed.query)
                candidate = (qs.get("code") or qs.get("authorizationCode") or [""])[0]
                if candidate:
                    text = candidate.strip()
            except Exception:
                pass

        text = text.strip().strip("\"'")
        if not re.fullmatch(r"[A-Za-z0-9._~-]{16,256}", text):
            raise ValueError(
                "El authorizationCode de Epic no parece válido. "
                "Copia solo el valor del campo authorizationCode."
            )
        return text

    def complete_epic_auth(self, code):
        parsed_code = self._parse_epic_authorization_code(code)
        try:
            data = epic_request_token({"grant_type": "authorization_code", "code": parsed_code, "token_type": "eg1"})
        except urllib.error.HTTPError as exc:
            detail = ""
            try:
                detail = exc.read().decode("utf-8", errors="replace")[:1000]
            except Exception:
                pass
            if "corrective_action_required" in detail:
                raise RuntimeError(
                    "Epic requiere completar una acción en su web (por ejemplo aceptar su política). "
                    "Complétala, pulsa 'Abrir Epic otra vez' y copia un código nuevo."
                ) from exc
            raise RuntimeError(
                f"Epic rechazó el código ({exc.code}). Genera uno nuevo y vuelve a pegarlo."
            ) from exc

        refresh = data.get("refresh_token")
        if not refresh:
            raise RuntimeError("Epic no devolvió un refresh token.")
        save_epic_session({"refresh_token": refresh, "account_id": data.get("account_id")})
        with self.state_lock:
            self.epic_auth_pending = False
            self.epic_connected = True
            self.provider_messages["epic"] = "Epic conectado; sincronizando biblioteca…"
        self.start_provider_refresh()
        return True

    def snapshot(self):
        with self.state_lock:
            me_name = None
            if self.me:
                me_name = getattr(self.me, "first_name", None) or getattr(self.me, "username", None) or "Telegram"
            source_chat, source_topic = self.telegram_source_preferences()
            return {
                "version": APP_VERSION,
                "state": self.state,
                "error": self.error,
                "user": me_name,
                "chat": self.dialog.name if self.dialog else None,
                "topic": self.topic_name,
                "source_chat": source_chat,
                "source_topic": source_topic,
                "chat_kind": human_chat_kind(self.dialog) if self.dialog else None,
                "chat_count": self.chat_count,
                "scanning": self.scanning,
                "scanned_messages": self.scanned_messages,
                "file_count": len(self.items),
                "game_count": len(self.game_summaries) + sum(len(v) for v in self.provider_games.values()),
                "library_generation": self.library_generation,
                "qr_state": self.qr_state,
                "phone_login_state": self.phone_login_state,
                "native_pairing_state": self.native_pairing_state,
                "native_pairing_qr": self.native_pairing_qr,
                "native_pairing_error": self.native_pairing_error,
                "download_folder": str(default_download_folder(self.dialog.name if self.dialog else "chat")),
                "steam_count": len(self.provider_games.get("steam", [])),
                "steam_connected": self.steam_connected,
                "steam_auth_pending": self.steam_auth_pending,
                "epic_count": len(self.provider_games.get("epic", [])),
                "ubisoft_count": len(self.provider_games.get("ubisoft", [])),
                "ea_count": len(self.provider_games.get("ea", [])),
                "epic_connected": self.epic_connected,
                "epic_auth_pending": self.epic_auth_pending,
                "provider_syncing": self.provider_syncing,
                "provider_messages": dict(self.provider_messages),
            }

    def library_snapshot(self, offset=0, limit=250):
        offset = max(0, int(offset or 0))
        limit = max(1, min(int(limit or 250), 500))
        with self.state_lock:
            total = len(self.items)
            if offset > total:
                offset = total
            chunk = list(self.items[offset:offset + limit])
            return {"items": chunk, "offset": offset, "next_offset": offset + len(chunk), "total": total, "generation": self.library_generation}

    def games_snapshot(self):
        with self.state_lock:
            games = []
            for name, value in self.game_summaries.items():
                g = dict(value)
                g.update({"key": f"telegram:{name}", "source": "telegram", "source_id": name})
                games.append(g)
            for source in ("steam", "epic", "ubisoft", "ea", "microsoft", "minecraft"):
                games.extend(dict(x) for x in self.provider_games.get(source, []))
            games.sort(key=lambda x: ((x.get("name") or "").casefold(), x.get("source") or ""))
            return {"games": games, "total": len(games), "generation": self.library_generation, "file_count": len(self.items)}

    def _game_for_file_locked(self, message_id):
        """Exact library name, so the interface can show the game and its cover."""
        return self.item_by_id.get(message_id, {}).get("game") or "Sin agrupar"

    def _files_for_game_locked(self, game):
        groups = getattr(self, "_game_files", None)
        if groups is None:
            groups = {}
            for item in self.items:
                groups.setdefault(item.get("game") or "Sin agrupar", []).append(item)
            self._game_files = groups
        return groups.get(game, ())

    def game_items_snapshot(self, game):
        game = str(game or "")
        with self.state_lock:
            items = [dict(x) for x in self._files_for_game_locked(game)]
            items.sort(key=lambda x: (x.get("part") is None, x.get("part") or 0, (x.get("name") or "").casefold()))
            return {"game": game, "items": items, "total": len(items), "generation": self.library_generation}

    def jobs_snapshot(self):
        with self.state_lock:
            result = {key: dict(job) for key, job in self.jobs.items()}
        now = time.monotonic()
        for job in result.values():
            # Internal recovery data: the interface polls this several times a second.
            job.pop("pending_record", None)
            job.pop("_pause_requested", None)
            job.pop("_requeue_requested", None)
            job.pop("_cancel_requested", None)
            job["running"] = bool(job.pop("_running", False))
            last = job.pop("_last_progress_at", None)
            if job.get("status") == "downloading" and last is not None and now - last >= 3:
                job["speed_mbps"] = 0
                job["remaining_seconds"] = None
                job["stalled"] = True
        return result

    async def rescan(self):
        if not self.entity or not self.client or not self.client.is_connected():
            await self.retry_initialize(clear_chat=False)
            return True
        if self.scan_task and not self.scan_task.done():
            self.scan_task.cancel()
            try:
                await self.scan_task
            except asyncio.CancelledError:
                pass
        with self.state_lock:
            self.scanning = False
        self.scan_task = asyncio.create_task(self.scan_library())
        return True

    async def open_selected_in_telegram_desktop(self, ids):
        """Open the original message, leaving downloads to Telegram Desktop."""
        ids = list(dict.fromkeys(int(x) for x in ids if int(x) in self.item_by_id))
        if not ids:
            raise ValueError("Selecciona al menos un archivo de Telegram.")
        if not self.entity:
            raise RuntimeError("El chat de Telegram todavía no está conectado.")
        links = [telegram_desktop_link(self.entity, message_id) for message_id in ids]
        if not all(links):
            raise RuntimeError("Este chat no permite enlaces directos a mensajes. Usa la descarga integrada.")
        if os.name != "nt":
            raise RuntimeError("Telegram Desktop solo se puede abrir desde Windows.")
        # Do not open dozens of windows for multipart downloads. Give the user a
        # safe, local list of links and open the first actual archive message.
        if len(links) > 1:
            link_file = APP_DIR / "telegram_desktop_enlaces.txt"
            link_file.write_text("Enlaces a los mensajes originales del archivo:\n\n" +
                                 "\n".join(links) + "\n", encoding="utf-8")
        os.startfile(links[0])
        message = ("Telegram Desktop: mensaje abierto. Descarga el archivo y pulsa Importar descargas."
                   if len(links) == 1 else
                   f"Primer mensaje abierto. Los {len(links)} enlaces están en {APP_DIR / 'telegram_desktop_enlaces.txt'}. "
                   "Descarga todas las partes antes de importar.")
        return {"ok": True, "message": message, "links": len(links)}

    def import_telegram_desktop_downloads(self, ids):
        """Import deliberately selected, fully downloaded files without running them."""
        ids = list(dict.fromkeys(int(x) for x in ids if int(x) in self.item_by_id))
        if not ids:
            raise ValueError("Selecciona archivos de la carpeta para importar.")
        dest_root = default_download_folder(self.dialog.name if self.dialog else "chat")
        imported, already, missing = [], [], []
        for message_id in ids:
            item = self.item_by_id[message_id]
            name = str(item.get("download_name") or item.get("name") or "")
            size = int(item.get("size") or 0)
            src = telegram_desktop_find_download(name, size)
            if src is None:
                missing.append(name)
                continue
            folder = dest_root / game_folder_for_item(item)
            folder.mkdir(parents=True, exist_ok=True)
            dst = folder / name
            if dst.is_file():
                if dst.stat().st_size == size:
                    already.append(name)
                else:
                    missing.append(name + " (el destino existe con otro tamaño)")
                continue
            temp = folder / (name + ".telegramdesktop-import.tmp")
            try:
                shutil.copy2(src, temp)
                if temp.stat().st_size != size or src.stat().st_size != size:
                    raise IOError("El archivo aún se está descargando o cambió de tamaño")
                temp.replace(dst)
                # This marker is intentionally NOT the trusted Telethon document
                # identity: a same-name/same-size file alone is not proof.
                _atomic_write_json(download_identity_path(dst), {
                    "imported_from_telegram_desktop": True, "message_id": str(message_id),
                    "size": size,
                })
                imported.append(name)
            finally:
                temp.unlink(missing_ok=True)
        return {"ok": True, "imported": len(imported), "existing": len(already),
                "missing": missing[:25], "message":
                f"Importados {len(imported)}; ya existían {len(already)}; pendientes {len(missing)}. "
                "No se ejecutan instaladores ni se extraen archivos importados automáticamente."}

    async def start_download_game(self, game, force=False):
        """One click from a Telegram game card: resolve every known file on the server.

        The UI does not need to open the folder or load every file first. The
        exact game name must come from the indexed chat, never a disk path.
        """
        game = str(game or "")
        with self.state_lock:
            ids = [int(item["id"]) for item in self._files_for_game_locked(game) if item.get("id") in self.item_by_id]
        if not ids:
            raise ValueError("No se han encontrado archivos para ese juego. Actualiza Telegram.")
        return await self.start_download(ids, force=force)

    # ---- Queue: one game at a time, in the order the user chooses ----------

    def _queue_edge_locked(self, front):
        orders = [job.get("queue_order", 0) for job in self.jobs.values()
                  if job.get("status") in ("queued", "downloading", "extracting")]
        if not orders:
            return 0
        return min(orders) - 1 if front else max(orders) + 1

    def _pump_downloads(self):
        """Start the next queued job when nothing else is being transferred."""
        with self.state_lock:
            if any(job.get("_running") for job in self.jobs.values()):
                return
            waiting = [(job.get("queue_order", 0), job_id) for job_id, job in self.jobs.items()
                       if job.get("status") == "queued"]
            if not waiting:
                return
            job_id = min(waiting)[1]
            self.jobs[job_id]["_running"] = True
            if self.jobs[job_id].get("name") == "En cola":
                self.jobs[job_id]["name"] = "Conectando con Telegram…"
            ids = list(self.jobs[job_id].get("ids") or [])
        asyncio.create_task(self._run_queued_download(job_id, ids))

    async def _run_queued_download(self, job_id, ids):
        try:
            await self._download_job(job_id, ids)
        finally:
            with self.state_lock:
                if job_id in self.jobs:
                    self.jobs[job_id]["_running"] = False
            self._pump_downloads()

    async def prioritize_download(self, job_id):
        """Put a waiting job first; the one in progress keeps its data and waits."""
        with self.state_lock:
            job = self.jobs.get(job_id)
            if not job or job.get("status") != "queued" or job.get("_running"):
                raise ValueError("La descarga ya no está en la cola.")
            job["queue_order"] = self._queue_edge_locked(True)
            record = job.get("pending_record")
            if record in self.pending_downloads:
                self.pending_downloads.remove(record)
                self.pending_downloads.insert(0, record)
                self._save_pending_downloads()
            for other_id, other in self.jobs.items():
                # Extracting is short and cannot be continued halfway.
                if other.get("_running") and other.get("status") in ("queued", "downloading"):
                    other["_requeue_requested"] = True
                    self.download_cancel_events[other_id].set()
        self._pump_downloads()

    def _reserved_space_locked(self, folder):
        """Room that the unfinished downloads of the same drive still need."""
        drive = Path(folder).drive.casefold()
        total = 0
        for job in self.jobs.values():
            if (job.get("status") in ("queued", "downloading") and job.get("folder")
                    and Path(job["folder"]).drive.casefold() == drive):
                items = [self.item_by_id[i] for i in job.get("ids") or [] if i in self.item_by_id]
                total += download_space_needed(items, Path(job["folder"]))[0]
        return total

    async def start_download(self, ids, recovered=None, force=False):
        """Queue an in-app transfer without opening Telegram Desktop.

        Deduplicate repeated clicks and protect a running file from concurrent
        writers; the client already supports multiple parallel MTProto ranges.
        """
        if not self.entity or not self.client or not self.client.is_connected():
            raise RuntimeError("Telegram no está conectado. Vuelve a conectar tu cuenta y pulsa Descargar.")
        with self.state_lock:
            ids = list(dict.fromkeys(int(x) for x in ids if int(x) in self.item_by_id))
            if not ids:
                raise ValueError("No hay archivos seleccionados.")
            wanted = set(ids)
            active = [(jid, job) for jid, job in self.jobs.items()
                      if job.get("status") in ("queued", "downloading", "extracting", "paused")]
            for jid, job in active:
                if wanted == set(job.get("ids") or []):
                    return jid  # double click: return the existing job
            busy = wanted.intersection(int(mid) for _, job in active for mid in job.get("ids") or [])
            if busy:
                raise RuntimeError("Ya se está descargando uno de estos archivos. Consulta el progreso.")
            job_id = uuid.uuid4().hex[:12]
            chat_name = self.dialog.name if self.dialog else "chat"
            folder = (recovered or {}).get("folder") or str(default_download_folder(chat_name))
            if recovered is None:
                check_download_space([self.item_by_id[i] for i in ids], Path(folder),
                                     self._reserved_space_locked(folder), force)
            queue_order = self._queue_edge_locked(False)
            self.jobs[job_id] = {
                "id": job_id, "status": "queued", "current": 0, "total": len(ids),
                "percent": 0, "name": "En cola", "error": None, "queue_order": queue_order, "_running": False,
                "folder": folder, "ids": ids, "speed_mbps": 0,
                "game": self._game_for_file_locked(ids[0]),
                "created_at": time.time(),
            }
            self.download_cancel_events[job_id] = threading.Event()
            if recovered is None:
                documents = [str(getattr(getattr(self.telegram_messages.get(i), "document", None), "id", "")) for i in ids] if hasattr(self, "telegram_messages") else []
                self.pending_downloads.append({"account_id": str(getattr(getattr(self, "me", None), "id", "")),
                    "chat_id": str(getattr(self.entity, "id", "")),
                    "topic": self.topic_id, "ids": ids, "folder": folder, "documents": documents})
                try:
                    self._save_pending_downloads()
                except Exception:
                    self.pending_downloads.pop()
                    self.download_cancel_events.pop(job_id, None)
                    self.jobs.pop(job_id, None)
                    raise
            else:
                self.pending_downloads.remove(recovered)
                self.pending_downloads.append(recovered)
            self.jobs[job_id]["pending_record"] = recovered or self.pending_downloads[-1]
        self._pump_downloads()
        return job_id

    def pause_download(self, job_id):
        with self.state_lock:
            job = self.jobs.get(job_id)
            event = self.download_cancel_events.get(job_id)
            if not job or not event or job.get("status") not in ("queued", "downloading", "extracting"):
                raise ValueError("La descarga ya no está activa.")
            record = job.get("pending_record")
            if isinstance(record, dict):
                record["paused"] = True
                try:
                    self._save_pending_downloads()
                except Exception:
                    record.pop("paused", None)
                    raise
            if job.get("status") == "queued" and job.get("_running") is False:
                job.update({"status": "paused", "name": "Descarga pausada", "speed_mbps": 0})
                return  # Still waiting: there is no transfer to stop.
            job["_pause_requested"] = True
            event.set()

    def cancel_download(self, job_id):
        with self.state_lock:
            job = self.jobs.get(job_id)
            event = self.download_cancel_events.get(job_id)
            if not job or not event or job.get("status") not in ("queued", "downloading", "extracting", "paused"):
                raise ValueError("La descarga ya no está activa.")
            if job.get("status") == "paused" or job.get("status") == "queued" and job.get("_running") is False:
                record = job.get("pending_record")
                if record in self.pending_downloads:
                    index = self.pending_downloads.index(record)
                    self.pending_downloads.remove(record)
                    try:
                        self._save_pending_downloads()
                    except Exception:
                        self.pending_downloads.insert(index, record)
                        raise
                job.update({"status": "cancelled", "name": "Descarga cancelada", "speed_mbps": 0})
            else:
                job["_pause_requested"] = False
                job["_cancel_requested"] = True
                event.set()

    def clear_downloads(self, job_id=""):
        """Forget one finished download, or all of them. Files are not touched."""
        with self.state_lock:
            finished = [key for key, job in self.jobs.items()
                        if job.get("status") in ("done", "error", "cancelled") and not job.get("_running")
                        and (not job_id or key == job_id)]
            if job_id and not finished:
                raise ValueError("La descarga ya no está en la lista.")
            # A failed download would otherwise come back when Connectel opens.
            records = [self.jobs[key].get("pending_record") for key in finished]
            kept = [saved for saved in self.pending_downloads if not any(saved is record for record in records)]
            if len(kept) != len(self.pending_downloads):
                previous, self.pending_downloads = self.pending_downloads, kept
                try:
                    self._save_pending_downloads()
                except Exception:
                    self.pending_downloads = previous
                    raise
            for key in finished:
                del self.jobs[key]
                self.download_cancel_events.pop(key, None)
            return len(finished)

    async def resume_download(self, job_id):
        if not self.entity or not self.client or not self.client.is_connected():
            raise RuntimeError("Telegram no está conectado. Vuelve a conectar tu cuenta.")
        with self.state_lock:
            job = self.jobs.get(job_id)
            if not job or job.get("status") != "paused":
                raise ValueError("La descarga no está pausada.")
            record = job.get("pending_record") or {}
            if (record.get("account_id") != str(getattr(self.me, "id", "")) or
                    record.get("chat_id") != str(getattr(self.entity, "id", "")) or
                    record.get("topic") != self.topic_id):
                raise RuntimeError("La cuenta o el tema de Telegram han cambiado; no se puede reanudar.")
            ids = list(job.get("ids") or [])
            documents = [str(getattr(getattr(self.telegram_messages.get(i), "document", None), "id", "")) for i in ids]
            if not ids or not all(documents) or record.get("documents") != documents:
                raise RuntimeError("Los archivos de Telegram han cambiado; actualiza la biblioteca.")
            record.pop("paused", None)
            try:
                self._save_pending_downloads()
            except Exception:
                record["paused"] = True
                raise
            self.download_cancel_events[job_id] = threading.Event()
            job.update({"status": "queued", "name": "En cola", "speed_mbps": 0,
                        "queue_order": self._queue_edge_locked(True),
                        "_running": False, "_pause_requested": False})
        self._pump_downloads()

    def _download_filename(self, item, message):
        """Keep original multipart names intact; disambiguate actual collisions."""
        name = target_filename(message)
        siblings = [x for x in self.items if x.get("game") == item.get("game") and
                    (x.get("download_name") or x.get("name")) == name]
        if len(siblings) > 1:
            stem, suffix = os.path.splitext(name)
            return safe_name(f"{stem}__telegram_{message.id}{suffix}", 190)
        return name

    async def _download_job(self, job_id, ids):
        downloaded_by_game = {}
        try:
            with self.state_lock:
                queued_folder = self.jobs[job_id].get("folder")
            destination = Path(queued_folder) if queued_folder else default_download_folder(self.dialog.name or "chat")
            destination.mkdir(parents=True, exist_ok=True)
            with self.state_lock:
                known = [dict(self.item_by_id[i]) for i in ids if i in self.item_by_id]
            # Hours may have passed in the queue since the first check.
            check_download_space(known, destination, force=True)
            for pos, message_id in enumerate(ids, 1):
                if self.download_cancel_events[job_id].is_set():
                    raise asyncio.CancelledError()
                with self.state_lock:
                    message = self.telegram_messages.get(message_id)
                if message is None:
                    message = await self.client.get_messages(self.entity, ids=message_id)
                if not message or not getattr(message, "file", None):
                    raise RuntimeError(f"Telegram no devolvió el archivo del mensaje {message_id}; actualiza el chat.")
                with self.state_lock:
                    known_item = dict(self.item_by_id.get(message_id, {}))
                    filename = self._download_filename(known_item, message)
                    # A selection can mix files from several games.
                    self.jobs[job_id]["game"] = known_item.get("game") or "Sin agrupar"
                game = game_folder_for_item(known_item)
                game_dir = destination / game
                new_game_dir = not game_dir.exists()
                game_dir.mkdir(parents=True, exist_ok=True)
                if new_game_dir:
                    try:
                        (game_dir / ".connectel-download-source").write_text(
                            "Creada por Connectel para esta descarga.\n", encoding="utf-8")
                    except OSError as exc:
                        log(f"No se pudo marcar la carpeta de descarga {game_dir}: {exc}")
                final_path = game_dir / filename
                downloaded_by_game.setdefault(game_dir, []).append(final_path)
                expected = int(getattr(message.file, "size", 0) or 0)
                # Size alone is insufficient to trust a pre-existing file: two
                # different documents can have the exact same filename and size.
                document = getattr(message, "document", None)
                identity = {
                    "message_id": str(message_id),
                    "document_id": str(getattr(document, "id", "")),
                    "size": expected,
                }
                # A cached library entry may not yet have its Telegram message
                # in memory when the job is queued. Persist the document id as
                # soon as it is resolved so pause/restart can validate it.
                with self.state_lock:
                    record = self.jobs[job_id].get("pending_record")
                    if isinstance(record, dict) and record.get("ids") == ids:
                        documents = list(record.get("documents") or [])
                        documents.extend([""] * max(0, len(ids) - len(documents)))
                        old_document = documents[pos - 1]
                        if old_document and old_document != identity["document_id"]:
                            raise RuntimeError("El archivo de Telegram cambió; actualiza la biblioteca.")
                        if not old_document and identity["document_id"]:
                            documents[pos - 1] = identity["document_id"]
                            record["documents"] = documents
                            self._save_pending_downloads()
                metadata_path = download_identity_path(final_path)
                temp_path = final_path.with_suffix(final_path.suffix + ".part")
                old_metadata = read_download_identity(final_path, metadata_path)
                if old_metadata != identity and await asyncio.to_thread(
                        _telegram_recover_published_file, message, final_path, temp_path, expected,
                        self.download_cancel_events[job_id].is_set):
                    _atomic_write_json(metadata_path, identity)
                    try:
                        download_identity_path(temp_path, "resume").unlink(missing_ok=True)
                    except OSError as exc:
                        log("No se pudo limpiar el estado de reanudación: " + type(exc).__name__)
                    old_metadata = identity
                if (final_path.exists() and expected > 0 and
                        final_path.stat().st_size == expected and old_metadata == identity):
                    with self.state_lock:
                        self.jobs[job_id].update({"status": "downloading", "current": pos, "name": filename, "percent": int(pos * 100 / len(ids))})
                    continue
                # Preserve .part and its verified range map for resume.
                started = time.monotonic()
                speed_base = None
                speed_started = None
                last_bytes = None
                last_time = None
                current_speed = 0.0
                peak_speed = 0.0
                speed_history = []
                latest_current = -1
                def progress(current, total):
                    nonlocal speed_base, speed_started, last_bytes, last_time, current_speed, peak_speed, latest_current
                    if self.download_cancel_events[job_id].is_set():
                        raise asyncio.CancelledError()
                    now = time.monotonic()
                    advanced = current > latest_current
                    latest_current = current
                    # A resumed file can begin at, for example, 75% complete.
                    # Those already-stored bytes were not transferred now and
                    # must not inflate the displayed MiB/s.
                    if speed_base is None or current < speed_base:
                        speed_base = current
                        speed_started = now
                        last_bytes, last_time, current_speed = current, now, 0.0
                    file_fraction = min(current / total, 1) if total else 0
                    overall = ((pos - 1) + file_fraction) * 100 / len(ids)
                    elapsed = max(now - speed_started, 0.001)
                    if now - last_time >= 0.25:
                        current_speed = max(0, current - last_bytes) / (1024 * 1024 * (now - last_time))
                        peak_speed = max(peak_speed, current_speed)
                        speed_history.append(round(current_speed, 2))
                        if len(speed_history) > 60:
                            del speed_history[:-60]
                        last_bytes, last_time = current, now
                    speed = round(current_speed, 2)
                    with self.state_lock:
                        if job_id in self.jobs:
                            if advanced:
                                self.jobs[job_id]["_last_progress_at"] = now
                            self.jobs[job_id].update({
                                "status": "downloading", "current": pos, "name": filename,
                                "percent": int(overall), "progress_percent": overall, "speed_mbps": speed,
                                "average_mib_s": round(max(0, current - speed_base) / (1024 * 1024 * elapsed), 2),
                                "peak_mib_s": round(peak_speed, 2),
                                "speed_history": list(speed_history),
                                "remaining_seconds": max(0, total-current)/(current_speed*1024*1024) if current_speed > 0 else None,
                            })

                def waiting(seconds):
                    with self.state_lock:
                        if job_id in self.jobs:
                            self.jobs[job_id].update({"status": "downloading", "speed_mbps": 0,
                                "connections": 0, "remaining_seconds": None,
                                "name": f"Telegram pide esperar {seconds} segundos"})
                progress.waiting = waiting
                def verifying():
                    with self.state_lock:
                        if job_id in self.jobs:
                            self.jobs[job_id].update({"status": "downloading", "speed_mbps": 0,
                                "name": "Verificando bloques guardados…", "remaining_seconds": None})
                progress.verifying = verifying
                progress.cancel_check = self.download_cancel_events[job_id].is_set
                def network_waiting(seconds):
                    with self.state_lock:
                        if job_id in self.jobs:
                            self.jobs[job_id].update({"status": "downloading", "speed_mbps": 0,
                                "connections": 0, "remaining_seconds": None,
                                "name": f"Sin conexión; reintentando en {seconds} segundos"})
                progress.network_waiting = network_waiting

                account_id = getattr(getattr(self, "me", None), "id", None)
                native_done = False
                published = False
                def publish():
                    nonlocal published
                    if self.download_cancel_events[job_id].is_set():
                        raise asyncio.CancelledError()
                    if not temp_path.exists() or (expected and temp_path.stat().st_size != expected):
                        raise IOError(f"Archivo incompleto: {filename}")
                    os.replace(temp_path, final_path)
                    _atomic_write_json(metadata_path, identity)
                    published = True
                mode_for_file = download_mode()
                if _prefer_tdlib(mode_for_file, expected, account_id, temp_path):
                    with self.state_lock:
                        self.jobs[job_id].update({"transfer_backend": "TDLib", "transfer_mode": mode_for_file,
                                                  "connections": 0, "pending_blocks": 0})
                    native_done = await asyncio.to_thread(
                        _download_with_tdlib, self.config.get("api_id"), self.config.get("api_hash"),
                        account_id, message, temp_path, expected, progress, publish,
                    )
                if not native_done:
                    with self.state_lock:
                        self.jobs[job_id]["transfer_backend"] = "Telethon"
                    def connections(value):
                        with self.state_lock:
                            self.jobs[job_id]["connections"] = value
                    def pending(value):
                        with self.state_lock:
                            self.jobs[job_id]["pending_blocks"] = value
                    def mode(value):
                        with self.state_lock:
                            self.jobs[job_id]["transfer_mode"] = value
                    def reads(value):
                        with self.state_lock:
                            self.jobs[job_id]["pending_reads"] = value
                    connections.pending = pending
                    connections.mode = mode
                    connections.reads = reads
                    await retry_telegram_media(self.client, message, temp_path, expected, progress,
                                               self.download_cancel_events[job_id], telemetry=connections,
                                               preserve_resume=True)
                if self.download_cancel_events[job_id].is_set():
                    raise asyncio.CancelledError()
                elapsed = max(time.monotonic() - started, 0.001)
                log(f"Telegram download: {expected} bytes, {elapsed:.1f} s, {expected / (1024 * 1024 * elapsed):.2f} MiB/s")
                if not published:
                    # The verified range map remains available if the process
                    # stops between rename and the atomic identity commit.
                    publish()
                try:
                    download_identity_path(temp_path, "resume").unlink(missing_ok=True)
                except OSError as exc:
                    log("No se pudo limpiar el estado de reanudación: " + type(exc).__name__)
                if message.date:
                    try:
                        ts = message.date.timestamp()
                        os.utime(final_path, (ts, ts))
                    except OSError:
                        pass

            warnings = []
            extracted = []
            for game_dir, paths in downloaded_by_game.items():
                with self.state_lock:
                    available = [it for it in self.items if game_folder_for_item(it) == game_dir.name]
                missing = telegram_missing_volumes(available)
                if missing:
                    warnings.append(f"{game_dir.name}: partes ausentes " +
                                    ", ".join(str(i) for i in missing[:20]))
                elif len(paths) < len(available):
                    warnings.append(f"{game_dir.name}: quedan archivos del juego sin descargar")
                else:
                    with self.state_lock:
                        self.jobs[job_id].update({"status": "extracting", "name": f"Descomprimiendo {game_dir.name}",
                                                  "game": available[0].get("game") if available else game_dir.name,
                                                  "speed_mbps": 0, "remaining_seconds": None})
                    folder = await asyncio.to_thread(_extract_downloaded_game, game_dir, paths,
                                                       self.download_cancel_events[job_id].is_set)
                    if folder is not None:
                        extracted.append(folder)
                    try:
                        installer = await asyncio.to_thread(_launch_downloaded_installer, game_dir)
                        if installer is not None:
                            log(f"Instalador iniciado: {installer}")
                    except (OSError, RuntimeError) as exc:
                        # The download and extraction succeeded. A denied UAC
                        # prompt must not turn a verified download into 100% error.
                        warnings.append(f"{game_dir.name}: instalador pendiente ({exc})")
                        log(f"Instalador pendiente en {game_dir}: {exc}")
            if not downloaded_by_game:
                raise RuntimeError("No se encontraron archivos descargables para la selección.")
            label = ("Descarga y descompresión terminadas · " + ", ".join(str(p) for p in extracted)
                     if extracted else "Descarga terminada · archivos guardados")
            if warnings:
                label += " · " + "; ".join(warnings)[:160]
            with self.state_lock:
                self.jobs[job_id].update({
                    "status": "done", "current": len(ids), "percent": 100,
                    "name": label, "speed_mbps": 0,
                })
        except asyncio.CancelledError:
            with self.state_lock:
                requested = self.download_cancel_events[job_id].is_set()
                paused = requested and self.jobs[job_id].get("_pause_requested", False)
                requeued = self.jobs[job_id].pop("_requeue_requested", False) and not paused
                if requeued and self.jobs[job_id].get("_cancel_requested"):
                    requeued = False
                self.jobs[job_id].update({"status": "paused" if paused else "cancelled" if requested else "interrupted",
                                          "name": "Descarga pausada" if paused else "Descarga cancelada" if requested else "Descarga interrumpida",
                                          "speed_mbps": 0})
                if requeued:
                    self.download_cancel_events[job_id] = threading.Event()
                    self.jobs[job_id].update({"status": "queued", "name": "En cola", "remaining_seconds": None})
        except TELEGRAM_TRANSFER_WAIT as exc:
            with self.state_lock:
                self.jobs[job_id].update({"status": "error", "error": f"Telegram pide esperar {exc.seconds} segundos."})
        except Exception as exc:
            log(traceback.format_exc())
            with self.state_lock:
                self.jobs[job_id].update({"status": "error", "error": str(exc)})
        finally:
            with self.state_lock:
                job = self.jobs.get(job_id, {})
                if job.get("status") in ("done", "cancelled"):
                    record = job.get("pending_record")
                    if record in self.pending_downloads:
                        self.pending_downloads.remove(record)
                        self._save_pending_downloads()

    async def logout(self):
        if self.client:
            try:
                await self.client.log_out()
            except Exception:
                pass
        for path in [SESSION_PATH.with_suffix(".session"), SESSION_PATH.with_suffix(".session-journal")]:
            try:
                if path.exists():
                    path.unlink()
            except OSError:
                pass
        with self.state_lock:
            self.state = "needs_login"
            self.items = []
            self._game_files = None
            self.item_by_id = {}
            self.telegram_messages = {}
            self.game_summaries = {}
            self.dialog = None
            self.entity = None
        return True

    async def shutdown(self):
        if self.scan_task and not self.scan_task.done():
            self.scan_task.cancel()
        if self.client:
            try:
                await self.client.disconnect()
            except Exception:
                pass
        return True




class AppServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, addr, handler, backend, token):
        super().__init__(addr, handler)
        self.backend = backend
        self.token = token


class Handler(BaseHTTPRequestHandler):
    server_version = "TelegramVaultNative/3"

    def log_message(self, fmt, *args):
        pass

    def _authorized(self):
        return self.headers.get("X-App-Token") == self.server.token

    def _json(self, obj, status=200):
        data = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        try:
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            # The native window has closed or cancelled this request.
            self.close_connection = True

    def _read_json(self):
        length = int(self.headers.get("Content-Length", "0") or 0)
        if not 0 <= length <= 1024 * 1024:
            raise ValueError("Tamaño de petición no válido")
        raw = self.rfile.read(length) if length else b"{}"
        return json.loads(raw.decode("utf-8") or "{}")

    def do_GET(self):
        parsed = urlparse(self.path)
        if not self._authorized():
            self._json({"error": "No autorizado"}, 403)
            return
        try:
            if parsed.path == "/api/status":
                self._json(self.server.backend.snapshot())
            elif parsed.path == "/api/library":
                qs = parse_qs(parsed.query)
                try:
                    offset = int((qs.get("offset") or ["0"])[0])
                    limit = int((qs.get("limit") or ["250"])[0])
                except ValueError:
                    offset, limit = 0, 250
                self._json(self.server.backend.library_snapshot(offset, limit))
            elif parsed.path == "/api/games":
                self._json(self.server.backend.games_snapshot())
            elif parsed.path == "/api/game-files":
                qs = parse_qs(parsed.query)
                game = (qs.get("game") or [""])[0]
                self._json(self.server.backend.game_items_snapshot(game))
            elif parsed.path == "/api/jobs":
                self._json({"jobs": self.server.backend.jobs_snapshot()})
            else:
                self._json({"error": "No encontrado"}, 404)
        except Exception as exc:
            log(traceback.format_exc())
            self._json({"error": str(exc)}, 500)

    def do_POST(self):
        if not self._authorized():
            self._json({"error": "No autorizado"}, 403)
            return
        parsed = urlparse(self.path)
        try:
            body = self._read_json()
            b = self.server.backend
            if parsed.path == "/api/config":
                b.submit(b.save_credentials(body.get("api_id"), body.get("api_hash"), body.get("phone", ""))).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/telegram/source":
                b.submit(b.configure_telegram_source(body.get("chat"), body.get("topic"))).result(3)
                self._json({"ok": True})
            elif parsed.path == "/api/telegram/native/pair":
                b.start_native_pairing()
                self._json({"ok": True})
            elif parsed.path == "/api/telegram/native/confirm":
                b.submit(b.confirm_native_pairing())
                self._json({"ok": True})
            elif parsed.path == "/api/telegram/native/password":
                b.submit_native_password(body.get("password"))
                self._json({"ok": True})
            elif parsed.path == "/api/qr":
                result = b.submit(b.start_qr()).result(30)
                self._json(result)
            elif parsed.path == "/api/telegram/phone/send-code":
                b.submit(b.request_phone_code(body.get("phone", ""))).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/telegram/phone/sign-in":
                b.submit(b.submit_phone_code(body.get("code", ""))).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/password":
                b.submit(b.submit_password(body.get("password", ""))).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/rescan":
                b.start_provider_refresh()
                if "telegram" in enabled_vault_sources():
                    b.submit(b.rescan())
                self._json({"ok": True})
            elif parsed.path == "/api/providers/steam/connect":
                self._json(b.start_steam_connect())
            elif parsed.path == "/api/providers/steam/complete":
                b.complete_steam_auth(body.get("token", ""))
                self._json({"ok": True})
            elif parsed.path == "/api/providers/epic/connect":
                self._json(b.start_epic_connect())
            elif parsed.path == "/api/providers/epic/complete":
                b.complete_epic_auth(body.get("code", ""))
                self._json({"ok": True})
            elif parsed.path == "/api/providers/refresh":
                if body.get("pending_only"):
                    b.start_provider_refresh(pending_only=True)
                else:
                    b.start_provider_refresh()
                self._json({"ok": True})
            elif parsed.path == "/api/providers/ea/sync":
                b.start_ea_sync()
                self._json({"ok": True})
            elif parsed.path == "/api/providers/action":
                result = b.provider_action(
                    body.get("source", ""), body.get("source_id", ""),
                    body.get("launcher_id", ""), body.get("action", ""), body.get("name", ""),
                )
                self._json(result)
            elif parsed.path == "/api/retry":
                clear_chat = bool(body.get("clear_chat"))
                b.submit(b.retry_initialize(clear_chat=clear_chat))
                self._json({"ok": True})
            elif parsed.path == "/api/download":
                job_id = b.submit(b.start_download(body.get("ids") or [], force=body.get("force") is True)).result(30)
                self._json({"ok": True, "job_id": job_id})
            elif parsed.path == "/api/download-game":
                job_id = b.submit(b.start_download_game(body.get("game") or "", force=body.get("force") is True)).result(30)
                self._json({"ok": True, "job_id": job_id})
            elif parsed.path == "/api/cancel-download":
                job_id = str(body.get("job_id") or "")
                b.cancel_download(job_id)
                self._json({"ok": True})
            elif parsed.path == "/api/downloads/clear":
                self._json({"ok": True, "removed": b.clear_downloads(str(body.get("job_id") or ""))})
            elif parsed.path == "/api/pause-download":
                b.pause_download(str(body.get("job_id") or ""))
                self._json({"ok": True})
            elif parsed.path == "/api/resume-download":
                b.submit(b.resume_download(str(body.get("job_id") or ""))).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/prioritize-download":
                b.submit(b.prioritize_download(str(body.get("job_id") or ""))).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/telegram/desktop":
                self._json(b.submit(b.open_selected_in_telegram_desktop(body.get("ids") or [])).result(20))
            elif parsed.path == "/api/telegram/import-desktop":
                self._json(b.import_telegram_desktop_downloads(body.get("ids") or []))
            elif parsed.path == "/api/open-folder":
                snap = b.snapshot()
                folder = Path(snap["download_folder"])
                game = body.get("game")
                if game:
                    with b.state_lock:
                        item = next((item for item in b.items if item.get("game") == game), None)
                    if item is None:
                        raise ValueError("El juego ya no está en el índice de Telegram.")
                    folder = folder / game_folder_for_item(item)
                folder.mkdir(parents=True, exist_ok=True)
                if os.name == "nt":
                    subprocess.Popen(["explorer.exe", str(folder)])
                self._json({"ok": True})
            elif parsed.path == "/api/logout":
                b.submit(b.logout()).result(30)
                self._json({"ok": True})
            elif parsed.path == "/api/shutdown":
                self._json({"ok": True})
                threading.Thread(target=self.server.shutdown, daemon=True).start()
            else:
                self._json({"error": "No encontrado"}, 404)
        except LowDiskSpace as exc:
            self._json({"ok": False, "confirm": str(exc)})
        except Exception as exc:
            log(traceback.format_exc())
            self._json({"error": str(exc)}, 400)


def main():
    backend = None
    server = None
    try:
        backend = TelegramBackend()
        token = secrets.token_urlsafe(28)
        server = AppServer(("127.0.0.1", 0), Handler, backend, token)
        port = server.server_address[1]
        backend.server_port = port
        handshake = os.environ.get("TELEGRAM_NATIVE_HANDSHAKE")
        if not handshake:
            raise RuntimeError("Falta TELEGRAM_NATIVE_HANDSHAKE")
        hp = Path(handshake)
        hp.parent.mkdir(parents=True, exist_ok=True)
        tmp = hp.with_suffix(hp.suffix + ".tmp")
        tmp.write_text(json.dumps({"port": port, "token": token}), encoding="utf-8")
        os.replace(tmp, hp)
        server.serve_forever(poll_interval=0.5)
    except Exception:
        log(traceback.format_exc())
        raise
    finally:
        if server:
            try:
                server.server_close()
            except Exception:
                pass
        if backend:
            try:
                backend.submit(backend.shutdown()).result(4)
            except Exception:
                pass
            try:
                backend.loop.call_soon_threadsafe(backend.loop.stop)
                backend.thread.join(timeout=2)
            except Exception:
                pass


if __name__ == "__main__":
    main()

"""Package the current build and its source without archived builds or caches."""

from pathlib import Path
from shutil import copy2
from zipfile import ZipFile, ZIP_DEFLATED

root = Path(__file__).resolve().parent
downloads = Path.home() / "Downloads"
exe = root / "Connectel_historial_portadas.exe"
copy2(exe, downloads / exe.name)
included = {".go", ".py", ".cs", ".mod", ".sum", ".md", ".txt", ".ico", ".png", ".syso", ".dll"}
extra = {"qrcode_bundle.zip", "ea_library_reader.exe"}
with ZipFile(downloads / "Connectel_historial_portadas_fuentes.zip", "w", ZIP_DEFLATED) as archive:
    for path in root.iterdir():
        if path.is_file() and not path.name.startswith("audit_temp") and (path.suffix in included or path.name in extra):
            archive.write(path, path.name)
    for folder in ("platform_icons", "restored_covers", "testdata"):
        for path in (root / folder).rglob("*"):
            if path.is_file():
                archive.write(path, path.relative_to(root))
print(downloads / exe.name)
print(downloads / "Connectel_historial_portadas_fuentes.zip")

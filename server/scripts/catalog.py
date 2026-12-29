import argparse
import hashlib
import json
from pathlib import Path
import re
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

bundle = Path(__file__).resolve().parents[1] / "internal/connectors/catalog/connector_catalog.zip"
parser = argparse.ArgumentParser(description="Edit the desktop catalog offline")
parser.add_argument("action", choices=("unpack", "pack"))
parser.add_argument("directory", type=Path)
parser.add_argument("--output", type=Path)
options = parser.parse_args()
folder = options.directory


def entries(catalog):
    data = json.loads(catalog)
    ids = [app["id"] for app in data["apps"]]
    if len(ids) != len(set(ids)) or set(ids) != set(data["setups"]):
        raise ValueError("Catalog IDs and setup entries must match")
    if any(not re.fullmatch(r"[a-zA-Z0-9_-]+", name) for name in ids):
        raise ValueError("Invalid application ID")
    return ["catalog.json", *(f"actions/{name}.json" for name in ids)]


def digest(files):
    checksum = hashlib.sha256()
    for name, content in files.items():
        json.loads(content)
        checksum.update(name.encode() + b"\0" + content + b"\0")
    return checksum.hexdigest()


if options.action == "unpack":
    with ZipFile(bundle) as archive:
        files = {name: archive.read(name) for name in entries(archive.read("catalog.json"))}
        manifest = archive.read("manifest.json")
    if digest(files) != json.loads(manifest)["contentSha256"]:
        raise ValueError("Catalog checksum mismatch")
    (folder / "actions").mkdir(parents=True)
    for name, content in files.items():
        (folder / name).write_bytes(content)
    (folder / "manifest.json").write_bytes(manifest)
else:
    if not options.output:
        parser.error("pack requires --output")
    files = {name: (folder / name).read_bytes() for name in entries((folder / "catalog.json").read_bytes())}
    manifest = json.loads((folder / "manifest.json").read_bytes())
    manifest["contentSha256"] = digest(files)
    files["manifest.json"] = json.dumps(manifest, separators=(",", ":")).encode()
    with ZipFile(options.output, "x") as archive:
        for name, content in files.items():
            archive.writestr(ZipInfo(name, (2000, 1, 1, 0, 0, 0)), content, compress_type=ZIP_DEFLATED)

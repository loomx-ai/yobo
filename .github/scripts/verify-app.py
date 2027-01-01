"""Compare all archive paths, modes, links and file hashes with the unpacked signed candidate."""
from pathlib import Path
import hashlib, os, stat, sys
def inventory(path):
    app=Path(path)
    entries={}
    assert app.exists() and app.name == "Yobo.app" and not app.is_symlink()
    for obj in sorted(app.rglob("*")):
        name=obj.relative_to(app).as_posix()
        mode=stat.S_IMODE(obj.lstat().st_mode)
        if obj.is_symlink():
            content="link "+os.readlink(obj)
        elif obj.is_dir():
            content="directory"
        else:
            assert obj.is_file() and (mode & 0o200), name
            content=hashlib.sha256(obj.read_bytes()).hexdigest()
        entries[name]=(mode,content)
    assert len(entries)>850 and 'Contents/MacOS/Yobo' in entries
    h=hashlib.sha256()
    for key,(mode,value) in entries.items():
        h.update(f"{mode:o} {value} {key}\n".encode())
    print("Application paths",len(entries),"inventory",h.hexdigest())
    return entries
first=inventory(sys.argv[1])
for other in sys.argv[2:]:
    current=inventory(other)
    assert first==current, sorted(n for n in first.keys()|current.keys() if first.get(n)!=current.get(n))[:12]

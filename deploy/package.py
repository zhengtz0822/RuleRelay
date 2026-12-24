"""Package an already built, clean release directory. Run with Python 3.10+."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / "dist"
BUILD = DIST / "standalone"


def notices(server):
    parts = []
    def add(name, folder):
        texts = []
        for item in sorted(folder.iterdir()):
            if item.is_file() and item.name.lower() in {
                "license", "license.txt", "license.md", "license-mit",
                "notice", "notice.txt", "copyright", "license.bsd"
            }:
                texts.append(item.read_text(encoding="utf-8", errors="replace"))
        parts.append(name + "\n" + "\n".join(texts))
    add("Go", Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()))
    modules = set()
    for system in (["windows", "linux"] if server else ["windows"]):
        output = subprocess.check_output([
            "go", "list", "-deps", "-f",
            "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}",
            "./server/cmd/receiver" if server else "./client/core"
        ], env={**os.environ, "GOOS":system,"GOARCH":"amd64","CGO_ENABLED":"0"}, text=True)
        modules.update(line for line in output.splitlines() if "|" in line)
    for line in sorted(modules):
        name, directory = line.split("|", 1)
        add(name, Path(directory))
    if server:
        web = ROOT / "server" / "web"
        lock = json.loads((web / "package-lock.json").read_text("utf-8"))
        for name, info in lock["packages"].items():
            if name and not info.get("dev") and (web/name).is_dir():
                add(name.split("node_modules/")[-1] + " " + info["version"] + " " + info.get("license",""), web/name)
    return "\n\n".join(parts)


def package(name, server, linux=False):
    src = BUILD / name
    doc = "接收端使用说明.md" if server else "客户端使用说明.md"
    shutil.copyfile(ROOT/"docs"/doc, src/"README.md")
    if server:
        extra = "rulerelay.service" if linux else "Start-Receiver.cmd"
        shutil.copyfile(ROOT/"deploy"/extra, src/extra)
    (src/"ThirdPartyNotices.txt").write_text(notices(server), encoding="utf-8")
    files = {}
    for f in sorted(src.rglob("*")):
        if not f.is_file():
            continue
        rel = f.relative_to(src)
        if f.is_symlink() or f.suffix.lower() in {".pem", ".rrinvite", ".key", ".sqlite", ".log", ".tmp"} or f.name.lower() in {
            "receiver.txt", "setup.txt", "settings.json", "client-settings.json"
        } or any(p.lower() in {"receiver-data","data"} for p in rel.parts):
            raise RuntimeError("Unexpected release file: " + str(rel))
        files[f.relative_to(BUILD).as_posix()] = f
    expected = set(files)
    if server:
        assert "rulerelay-receiver" in [p.name for p in files.values()] or "RuleRelay.Receiver.exe" in [p.name for p in files.values()]
        assert len(files)==4
    else:
        for part in ("RuleRelay.Desktop.exe","rule-relay.exe","coreclr.dll","hostfxr.dll","PresentationFramework.dll","network-core/mihomo.exe","network-core/wintun.dll"):
            assert name+"/"+part in expected
        assert name+"/RuleRelay.Receiver.exe" not in expected
    path = DIST / (name + (".tar.gz" if linux else ".zip"))
    if linux:
        with tarfile.open(path,"w:gz") as archive:
            for key,f in files.items():
                item=archive.gettarinfo(str(f),key)
                item.mode=0o755 if f.name=="rulerelay-receiver" else 0o644
                item.uid=item.gid=0
                item.uname=item.gname="root"
                with f.open("rb") as stream:
                    archive.addfile(item,stream)
        with tarfile.open(path) as archive:
            assert set(archive.getnames())==expected
            for k,f in files.items():
                assert archive.extractfile(k).read()==f.read_bytes()
    else:
        with zipfile.ZipFile(path,"w",zipfile.ZIP_DEFLATED,compresslevel=6) as archive:
            for key,f in files.items():
                archive.write(f,key)
        with zipfile.ZipFile(path) as archive:
            assert set(archive.namelist())==expected and not archive.testzip()
            for k,f in files.items():
                assert archive.read(k)==f.read_bytes()
    digest=hashlib.sha256(path.read_bytes()).hexdigest()
    (DIST/(path.name+".sha256")).write_text(digest+"  "+path.name+"\n", encoding="ascii")
    print(path.name,len(files),path.stat().st_size,digest)


if __name__=="__main__":
    os.chdir(ROOT)
    target = sys.argv[1] if len(sys.argv)>1 else "all"
    if target in ("all","client"):
        package("RuleRelay-Client-Windows-x64", False)
    if target in ("all","receiver"):
        package("RuleRelay-Receiver-Windows-x64", True)
        package("RuleRelay-Receiver-Linux-x64", True, True)

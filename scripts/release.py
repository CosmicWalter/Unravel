#!/usr/bin/env python3
"""Build standalone archives from an explicit list of public files."""
import hashlib
import io
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / "release"
PLATFORMS = ("linux-arm64", "linux-amd64", "darwin-arm64")
FILES = (
    "LICENSE", "README.md", "README.zh-CN.md",
    "deploy/install.sh", "deploy/opencode.json",
    "deploy/unravel.service", "deploy/unravel-agent.service",
)


def notices():
    def text(*args):
        return subprocess.check_output(args, text=True).strip()

    modules = text("go", "list", "-deps", "-f",
                   "{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}", ".")
    licenses = [("Go", Path(text("go", "env", "GOROOT")) / "LICENSE")]
    for line in sorted(set(modules.splitlines())):
        if line.strip():
            module, folder = line.split(" ", 1)
            for path in sorted(Path(folder).glob("LICENSE*")):
                licenses.append((module, path))
    for package in ("react", "react-dom", "scheduler", "lucide-react", "@fontsource-variable/inter"):
        licenses.append((package, ROOT / "web/node_modules" / package / "LICENSE"))
    return "\n".join(
        f"\n-- {name} / {path.name} --\n\n{path.read_text(encoding='utf8')}"
        for name, path in licenses
    ).encode()


def archive(platform, binary, third_party):
    target = OUTPUT / f"unravel-{platform}.tar.gz"
    files = {name: (ROOT / name).read_bytes() for name in FILES}
    files["unravel"] = binary.read_bytes()
    files["THIRD_PARTY.txt"] = third_party
    with tarfile.open(target, "w:gz") as out:
        for name, data in files.items():
            entry = tarfile.TarInfo(f"unravel-{platform}/{name}")
            entry.size = len(data)
            entry.mode = 0o755 if name in ("unravel", "deploy/install.sh") else 0o644
            out.addfile(entry, io.BytesIO(data))
    return f"{hashlib.sha256(target.read_bytes()).hexdigest()}  {target.name}\n"


def main():
    os.chdir(ROOT)
    os.environ["CGO_ENABLED"] = "0"
    OUTPUT.mkdir(exist_ok=True)
    subprocess.run(["npm", "run", "build", "--prefix", "web"], check=True)
    subprocess.run(["go", "test", "-trimpath", "./..."], check=True)
    subprocess.run(["go", "vet", "./..."], check=True)
    third_party = notices()
    checksums = []
    with tempfile.TemporaryDirectory() as temp:
        binary = Path(temp) / "unravel"
        for platform in PLATFORMS:
            system, arch = platform.split("-")
            subprocess.run(["go", "build", "-trimpath", "-buildvcs=false",
                            "-ldflags=-s -w", "-o", binary, "."], check=True,
                           env=dict(os.environ, GOOS=system, GOARCH=arch))
            checksums.append(archive(platform, binary, third_party))
    (OUTPUT / "SHA256SUMS").write_text("".join(checksums))
    print("".join(checksums), end="")


if __name__ == "__main__":
    main()

"""Exercise one native Barn release archive outside the source checkout."""

import argparse
import hashlib
import platform
import shutil
import socket
import subprocess
import tempfile
from pathlib import Path


def require(condition, detail):
    if not condition:
        raise RuntimeError(detail)


def run(cwd, exe, *args, status=0):
    print(f"{cwd} $ {exe.name} {args!r}", flush=True)
    result = subprocess.run([exe, *args], cwd=cwd, stdin=subprocess.DEVNULL, capture_output=True,
                            encoding="utf-8", errors="replace", timeout=120)
    limit = 1600 if result.returncode == status else None
    print(f"exit {result.returncode}\n{result.stdout[:limit]}\n{result.stderr[:limit]}", flush=True)
    require(result.returncode == status, f"expected exit {status}, got {result.returncode}")
    return result.stdout + result.stderr


def exchange(cwd, client, fail):
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        listener.listen()
        listener.settimeout(10)
        # Leave the peer silent. The client's own timer closes the socket
        # before its first write in the failure control.
        output = run(cwd, client, "--host", "127.0.0.1", "--port", str(listener.getsockname()[1]),
                     "--banner-wait", "1500" if fail else "0", "--max-duration", "1", "-c", "look",
                     status=1 if fail else 0)
        peer, _ = listener.accept()
        with peer:
            peer.settimeout(10)
            received = b"".join(iter(lambda: peer.recv(4096), b""))
        print(f"peer received {received!r}")
        require(received == (b"" if fail else b"look\r\n"), "unexpected command bytes")
        if fail:
            require("Error sending command" in output, "expected send failure")


def smoke(args, scratch):
    system = platform.system().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(
        platform.machine().lower())
    name = f"barn-{args.version}-{args.target}"
    suffix = ".zip" if args.target.startswith("windows-") else ".tar.gz"
    archive = args.dist / (name + suffix)
    print(f"archive {archive}, runner {system}-{arch}", flush=True)
    require(f"{system}-{arch}" == args.target, f"native runner unavailable for {args.target}")
    checksums = (args.dist / "SHA256SUMS").read_text(encoding="ascii").splitlines()
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    require(f"{digest}  {archive.name}" in checksums, f"checksum mismatch, observed {digest}")
    shutil.unpack_archive(archive, scratch)
    root = scratch / name
    for notice in ("LICENSE", "README.md", "THIRD_PARTY_LICENSES.txt"):
        require((root / notice).stat().st_size > 0, f"empty {notice}")
    tools = {}
    for tool in ("barn", "moo", "moo_client", "barn_logs"):
        exe = tools[tool] = root / (tool + (".exe" if system == "windows" else ""))
        identity = run(scratch, exe, "--version")
        require(identity.startswith(f"{tool} {args.version.removeprefix('v')} (git {args.revision},"),
                f"expected {args.version} at {args.revision}")
        require(f"{system}/{arch}" in identity, "wrong build platform")
        require("Usage:" in run(scratch, exe, "--help"), "missing help")
    barn = tools["barn"]
    for cwd in (root, scratch):
        profiles = run(cwd, barn, "list-profiles", "--log-dir=")
        require("barn-linux-testdb-outbound-off" in profiles, "missing managed profile")
    db = scratch / "sample.db"
    shutil.copyfile(args.db, db)
    for cmd in ("eval", "dump", "verb-code", "list-verbs", "obj-info", "dump-obj-raw",
                "verb-lookup", "ancestry", "grep-verbs"):
        # A directory cannot be opened as a log file. Even if validation
        # regresses, logging setup will fail before any listener is reserved.
        error = run(scratch, barn, cmd, "--db", db, "--log-file", scratch, "", status=2)
        require("nonempty" in error, "expected empty argument diagnostic")
    def object_name(path):
        output = run(scratch, barn, "eval", "--db", path, "return #0.name;")
        values = [line for line in output.splitlines() if line.startswith("=> ")]
        require(len(values) == 1, f"expected one eval result for {path}")
        return values[0]

    before = object_name(db)
    for cmd, operand in (("verb-code", "#0:do_login_command"), ("obj-info", "#2"), ("dump", "copy.db")):
        run(scratch, barn, cmd, "--db", db, operand)
    require(object_name("copy.db") == before, "dump changed #0.name")
    for fail in (False, True):
        exchange(scratch, tools["moo_client"], fail)
    print(f"PASS {archive.name}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dist", type=Path, required=True)
    parser.add_argument("--db", type=Path, required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--target", required=True)
    with tempfile.TemporaryDirectory() as directory:
        smoke(parser.parse_args(), Path(directory))

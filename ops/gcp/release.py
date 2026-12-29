#!/usr/bin/python3 -I
"""Root-owned Ubuntu deployment entry point. Its only input is a gzip tar on stdin."""

import contextlib
import ctypes
import gzip
import hashlib
import http.client
from html.parser import HTMLParser
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import ssl
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid


ACTIVE = {"frontend": Path("/var/www/hihired/build"), "backend": Path("/opt/hihired/backend")}
UPLOADS = Path("/var/lib/hihired/uploads")
SITE = "34.72.20.9"
UNIT = "hihired.service"
BACKEND_FILES = {"hihired-api", "generate_resume.py", "parse_resume.py"}
MIB = 1 << 20
# Compressed archive, expanded tar, and maximum regular file, in MiB.
LIMITS = {"frontend": (96, 192, 48), "backend": (96, 192, 160)}
ID = r"[0-9]{20}-[0-9a-f]{32}"
SCRIPT = re.compile(r"/static/js/main\.[a-fA-F0-9]{6,64}\.js\Z")


class ReleaseError(Exception):
    pass


def copy_bounded(source, destination, limit):
    total = 0
    while chunk := source.read(min(MIB, limit - total + 1)):
        total += len(chunk)
        if total > limit:
            raise ReleaseError("Archive exceeds size limit")
        destination.write(chunk)
    return total


class IndexScripts(HTMLParser):
    def __init__(self):
        super().__init__()
        self.main = set()

    def handle_starttag(self, tag, attrs):
        src = dict(attrs).get("src")
        if tag == "script" and src and SCRIPT.fullmatch(src):
            self.main.add(src)


def main_script(build):
    index = build / "index.html"
    if not index.is_file() or not 0 < index.stat().st_size <= 4 * MIB:
        raise ReleaseError("Missing or oversized frontend index.html")
    parser = IndexScripts()
    parser.feed(index.read_text(encoding="utf-8"))
    parser.close()
    if len(parser.main) != 1:
        raise ReleaseError("Expected exactly one same-origin main JS in index.html")
    url = next(iter(parser.main))
    js = build / url.lstrip("/")
    if not js.is_file() or not js.stat().st_size:
        raise ReleaseError("Main JS referenced by index.html is missing or empty")
    return url


def write_payload(component, stream, work):
    compressed_limit, expanded_limit, file_limit = (n * MIB for n in LIMITS[component])
    payload = work / "payload"
    payload.mkdir()
    seen = set()
    files = set()
    # Bound the entire expanded tar, including metadata and padding. tarfile never
    # sees gzip data directly and no archive ownership, permissions or links are applied.
    with tempfile.TemporaryFile(dir=work) as compressed, tempfile.TemporaryFile(dir=work) as plain:
        copy_bounded(stream, compressed, compressed_limit)
        compressed.seek(0)
        with gzip.GzipFile(fileobj=compressed) as decoder:
            copy_bounded(decoder, plain, expanded_limit)
        plain.seek(0)
        with tarfile.open(fileobj=plain, mode="r:") as bundle:
            for item in bundle:
                name = item.name
                parts = name.split("/")
                directory = item.type == tarfile.DIRTYPE
                if (name in seen or len(seen) >= 8192 or len(parts) > 32 or len(name) > 512
                        or any(p in ("", ".", "..") or len(p) > 128 for p in parts)
                        or "\\" in name or not name.isprintable()
                        or item.type not in (tarfile.REGTYPE, tarfile.AREGTYPE, tarfile.DIRTYPE)
                        or item.sparse is not None or item.linkname or item.size < 0
                        or item.size > file_limit or (directory and item.size)):
                    raise ReleaseError("Invalid or duplicate archive entry")
                seen.add(name)
                if component == "backend":
                    if directory or name not in BACKEND_FILES:
                        raise ReleaseError("Unexpected backend archive entry")
                else:
                    if parts[0] != "build" or (len(parts) == 1 and not directory):
                        raise ReleaseError("Expected frontend entries below build/")
                    parts = parts[1:]
                dest = payload.joinpath(*parts)
                if directory:
                    dest.mkdir(parents=True, exist_ok=True)
                else:
                    dest.parent.mkdir(parents=True, exist_ok=True)
                    with bundle.extractfile(item) as source, dest.open("xb") as output:
                        if copy_bounded(source, output, item.size) != item.size:
                            raise ReleaseError("Truncated archive entry")
                    files.add(name)
                    dest.chmod(0o755 if name == "hihired-api" else 0o644)
            # Disallow an ignored second archive or other data after the tar end marker.
            plain.seek(bundle.offset)
            if plain.read(1024) != b"\0" * 1024 or any(chunk.strip(b"\0") for chunk in iter(lambda: plain.read(MIB), b"")):
                raise ReleaseError("Unexpected data after tar end marker")
    for path, _, _ in os.walk(payload):
        Path(path).chmod(0o755)
    if component == "frontend":
        main_script(payload)
    else:
        if files != BACKEND_FILES or any(not (payload / n).stat().st_size for n in files):
            raise ReleaseError("Missing or empty backend file")
        with (payload / "hihired-api").open("rb") as binary:
            header = binary.read(20)
        if header[:6] != b"\x7fELF\x02\x01" or header[18:20] != b"\x3e\x00":
            raise ReleaseError("Expected a Linux x86-64 ELF executable")
        (payload / "uploads").symlink_to(UPLOADS)
    return payload


def systemctl(*args):
    return subprocess.run(
        ["/usr/bin/systemctl", *args, UNIT], env={"PATH": "/usr/bin:/bin", "LC_ALL": "C"},
        stdin=subprocess.DEVNULL, capture_output=True, text=True, check=True, timeout=90,
    ).stdout.strip()


def health(component, active):
    if component == "backend":
        conn = http.client.HTTPConnection("127.0.0.1", 8081, timeout=4)
        with contextlib.closing(conn):
            conn.request("GET", "/api/health")
            resp = conn.getresponse()
            body = resp.read(16385)
            if resp.status != 200 or len(body) > 16384:
                raise ReleaseError("Backend health check failed")
            data = json.loads(body)
            if not isinstance(data, dict) or data.get("status") != "healthy":
                raise ReleaseError("Backend health check failed")
        return
    js = main_script(active)
    for url, local in (("/", active / "index.html"), (js, active / js.lstrip("/"))):
        # Verify the public IP certificate and Host against this VM's actual Nginx.
        ctx = ssl.create_default_context()
        with contextlib.closing(http.client.HTTPSConnection(SITE, timeout=4, context=ctx)) as conn:
            with socket.create_connection(("127.0.0.1", 443), timeout=4) as local_socket:
                conn.sock = ctx.wrap_socket(local_socket, server_hostname=SITE)
                conn.request("GET", url, headers={"Accept-Encoding": "identity", "Cache-Control": "no-cache"})
                resp = conn.getresponse()
                if resp.status != 200:
                    raise ReleaseError(f"Nginx returned {resp.status} for {url}")
                with local.open("rb") as expected:
                    while chunk := expected.read(MIB):
                        if resp.read(len(chunk)) != chunk:
                            raise ReleaseError(f"Nginx served different content for {url}")
                    if resp.read(1):
                        raise ReleaseError(f"Nginx served additional content for {url}")


def check_active(component, active):
    if component == "backend":
        systemctl("restart")
    deadline = time.monotonic() + 35
    while True:
        try:
            health(component, active)
            return
        except (OSError, http.client.HTTPException, ValueError, ReleaseError) as exc:
            if time.monotonic() >= deadline:
                raise ReleaseError(f"{component} did not become healthy: {exc}") from exc
            time.sleep(1)


def exchange(a, b):
    # Ubuntu's renameat2 supports swapping even a real directory with a symlink.
    # Both entries are on the same filesystem. No intermediate missing active path.
    call = ctypes.CDLL(None, use_errno=True).renameat2
    call.argtypes = [ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint]
    if call(-100, os.fsencode(a), -100, os.fsencode(b), 2) != 0:
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code))


def points_to(link, target):
    return link.is_symlink() and os.readlink(link) == str(target)


def trusted_directory(path):
    info = path.lstat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != 0 or info.st_mode & 0o022:
        raise ReleaseError(f"Expected a root-controlled directory at {path}")


def state_directory(active):
    for directory in reversed(active.parents):
        trusted_directory(directory)
    state = active.parent / ".hihired-release"
    marker = state / ".owner-v1"
    if not state.exists():
        state.mkdir(mode=0o700)
        marker.write_text("hihired-release-v1\n", encoding="ascii")
        state.chmod(0o755)
    trusted_directory(state)
    if marker.is_symlink() or not marker.is_file() or marker.read_bytes() != b"hihired-release-v1\n":
        raise ReleaseError(f"Unrecognized deployment directory: {state}")
    return state


def require_active(active, state):
    if active.is_symlink():
        target = Path(os.readlink(active))
        if target.parent != state or not re.fullmatch("release-" + ID, target.name):
            raise ReleaseError(f"Active link points outside managed releases: {active}")
        trusted_directory(target)
    elif not active.is_dir():
        raise ReleaseError(f"Active directory missing: {active}")


def recover(component, active, state, slot, check, swap):
    release_id = slot.name.removeprefix("pending-")
    if not re.fullmatch(ID, release_id):
        raise ReleaseError("Unexpected pending record")
    new = state / ("release-" + release_id)
    if points_to(active, new):
        swap(active, slot)
    if not points_to(slot, new):
        raise ReleaseError("Pending record is inconsistent; saved versions retained")
    check(component, active)
    slot.unlink()
    shutil.rmtree(new)


def prune(state, active, previous):
    # Only remove releases made by this installer. Imported originals are never pruned.
    versions = sorted((p for p in state.iterdir() if re.fullmatch("release-" + ID, p.name)), reverse=True)
    keep = set(versions[:3])
    if previous is not None:
        keep.add(previous)
    if active.is_symlink():
        keep.add(Path(os.readlink(active)))
    for version in versions:
        if version not in keep:
            trusted_directory(version)
            shutil.rmtree(version)


def activate(component, active, state, payload, check=check_active, swap=exchange):
    release_id = f"{time.time_ns():020d}-{uuid.uuid4().hex}"
    new = state / ("release-" + release_id)
    slot = state / ("pending-" + release_id)
    payload.rename(new)
    try:
        slot.symlink_to(new)
    except BaseException:
        shutil.rmtree(new)
        raise
    try:
        swap(active, slot)
        check(component, active)
    except BaseException as exc:
        try:
            recover(component, active, state, slot, check, swap)
        except Exception as rollback_error:
            raise ReleaseError(
                f"Activation failed ({exc}); rollback could not be verified ({rollback_error}). "
                f"Recovery record retained at {slot}"
            ) from rollback_error
        raise ReleaseError(f"Activation failed; previous release restored: {exc}") from exc
    previous = Path(os.readlink(slot)) if slot.is_symlink() else None
    if previous is not None:
        slot.unlink()
    else:
        slot.rename(state / ("original-" + release_id))
    try:
        prune(state, active, previous)
    except (OSError, ReleaseError) as exc:
        print(f"Release is healthy but cleanup was incomplete: {exc}", file=sys.stderr)


def deploy(component):
    import fcntl  # Linux; extraction tests also run on Windows.
    import resource

    os.umask(0o077)
    # tarfile may parse extended headers before yielding an entry for validation.
    soft, hard = resource.getrlimit(resource.RLIMIT_AS)
    bounds = [n for n in (soft, hard, 512 * MIB) if n != resource.RLIM_INFINITY]
    resource.setrlimit(resource.RLIMIT_AS, (min(bounds), hard))
    active = ACTIVE[component]
    fd = os.open("/run/hihired-release.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "r+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        state = state_directory(active)
        require_active(active, state)
        if component == "backend":
            if systemctl("show", "--property=User", "--value") != "hihired":
                raise ReleaseError("Backend service must run as user hihired")
            if UPLOADS.is_symlink() or not UPLOADS.is_dir():
                raise ReleaseError(f"Persistent uploads directory missing: {UPLOADS}")
        for slot in state.glob("pending-*"):
            recover(component, active, state, slot, check_active, exchange)
        # The shared lock excludes any other active staging process. A hard kill
        # can leave a private TemporaryDirectory from an earlier attempt here.
        for abandoned in state.glob(".incoming-*"):
            if re.fullmatch(r"\.incoming-[a-z0-9_]{8}", abandoned.name):
                trusted_directory(abandoned)
                shutil.rmtree(abandoned)
        with tempfile.TemporaryDirectory(prefix=".incoming-", dir=state) as tmp:
            def timed_out(signum, frame):
                raise ReleaseError("Timed out receiving or validating release")

            signal.signal(signal.SIGALRM, timed_out)
            signal.alarm(240)
            try:
                payload = write_payload(component, sys.stdin.buffer, Path(tmp))
            finally:
                signal.alarm(0)
            activate(component, active, state, payload)
    print(f"{component} release is healthy", flush=True)


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.argv[1] not in ACTIVE or os.geteuid() != 0:
        sys.exit("Usage (root): hihired-release frontend|backend < release.tar.gz")
    try:
        deploy(sys.argv[1])
    except (OSError, ValueError, tarfile.TarError, EOFError, subprocess.SubprocessError, ReleaseError) as e:
        sys.exit(f"Release failed: {e}")

"""Put the pinned Mongoose fixture on every CI host that reads it.

FIXTURE/FIXTURE_SHA256 in .github/workflows/goodput-series.yml name a dump on
the workstation's C: drive, and SOUND_DB/SOUND_DB_SHA256 the sound catalog.
The workstation runners read them there; the
checkpoint comparison (toast-reads-mongoose-checkpoint.yml) also runs on hosts
that need their own copy at the same path:

  * the mongoose.world guests barn-ci and barn-ci-02 to -05 (merge queue):
    root:runner 0440 in /var/lib/barn-fixtures, symlinked at the pin path;
  * barn-compute (fuzzing), the same way: it reads the world exporter from it;
  * hylozoist (pull requests): the same path on its C: drive, read by its WSL;
  * the server cluster (fuzzing and goodput): root:barnrunner 0440 in
    /opt/cluster/barn-fixtures, which every server shares and the fuzz and
    goodput runners see at the pin path. Only the cluster gets the sound
    catalog: goodput is what reads it.

`sync` reads the pin on master and on the head of every open pull request from
this repository and copies each pinned dump a host lacks, from the workstation
with its existing keys (guests through `ssh -J root@mongoose.world`).
Every copy is checked against the pinned SHA-256 before it takes the pin's
name. The Windows scheduled task "Barn - Fixture distribution" runs `sync`
every five minutes from the clone C:/Users/Q/code/barn-fixture-sync, so a
re-pin needs no manual copy; the comparison job waits for its copy to arrive.
The clone is updated by hand (git pull), as the task runs it with Q's keys.

`check` reports each host without copying. A new guest or host is added to
GUESTS (or beside HYLOZOIST and CLUSTER) here, and nowhere else.

The dump holds real players' data: it only ever moves between these machines.
"""

import argparse
import datetime
import functools
import hashlib
import json
import pathlib
import re
import subprocess
import sys

REPO = "MongooseMoo/barn"
PIN_FILE = ".github/workflows/goodput-series.yml"
FIXTURE_DIR = "/mnt/c/Users/Q/projects/mongoose/db"
LOCAL_DIR = pathlib.Path("C:/Users/Q/projects/mongoose/db")
FIXTURE_NAME = re.compile(r"mongoose\.db\.new\.\d{4}-\d{2}-\d{2}T\d{4}")
SOUND_NAME = re.compile(r"sound\.sqlite\.\d{4}-\d{2}-\d{2}T\d{4}")
SHA256 = re.compile(r"[0-9a-f]{64}")

MONGOOSE_HOST = "root@mongoose.world"
GUESTS = {
    "barn-compute": 22822,
    "barn-ci": 22823,
    "barn-ci-02": 22824,
    "barn-ci-03": 22825,
    "barn-ci-04": 22826,
    "barn-ci-05": 22827,
}
GUEST_STORE = "/var/lib/barn-fixtures"
HYLOZOIST = "hylozoist.home.q-continuum.net"
CLUSTER = "root@192.168.0.110"
CLUSTER_STORE = "/opt/cluster/barn-fixtures"
SSH = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=20"]
SCP = ["scp", "-q", "-o", "BatchMode=yes", "-o", "ConnectTimeout=20"]


def log(message):
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    print(f"{stamp} {message}", flush=True)


# One upload of a dump takes about five minutes; a stalled connection is cut.
TIMEOUT = 30 * 60
FAILED = (subprocess.CalledProcessError, subprocess.TimeoutExpired)


def run(args, script=None):
    """Run a command; a script is sent on stdin as bytes (text mode would turn
    its newlines into CRLF on Windows, which bash rejects). Returns stdout."""
    data = script.encode() if script is not None else None
    return subprocess.run(args, input=data, capture_output=True, check=True,
                          timeout=TIMEOUT).stdout.decode(errors="replace")


def reason(error):
    stderr = getattr(error, "stderr", None) or b""
    if isinstance(stderr, bytes):
        stderr = stderr.decode(errors="replace")
    return stderr.strip() or str(error)


def parse_pin(text, key="FIXTURE"):
    """The (path, sha256) a goodput-series.yml pins under key, or None when it names none."""
    values = {}
    for line in text.splitlines():
        match = re.fullmatch(rf"\s+({key}|{key}_SHA256):\s+(\S+)\s*", line)
        if match:
            values[match.group(1)] = match.group(2)
    if key not in values or f"{key}_SHA256" not in values:
        return None
    return values[key], values[f"{key}_SHA256"]


def valid_pin(pin, name_form=FIXTURE_NAME):
    """Only a Mongoose dump or sound catalog in the fixture directory with a
    well-formed checksum is ever copied: a pull request cannot make this upload
    any other file."""
    path, sha = pin
    directory, _, name = path.rpartition("/")
    return directory == FIXTURE_DIR and name_form.fullmatch(name) and SHA256.fullmatch(sha)


def pin_refs(pulls):
    """master and the head of every open pull request from this repository."""
    refs = ["master"]
    for pull in pulls:
        repo = (pull.get("head") or {}).get("repo") or {}
        if repo.get("full_name") == REPO:
            refs.append(pull["head"]["sha"])
    return refs


def gh(path, raw=False):
    args = ["gh", "api", path]
    if raw:
        args += ["-H", "Accept: application/vnd.github.raw"]
    return run(args)


def pins():
    pulls = json.loads(gh(f"repos/{REPO}/pulls?state=open&per_page=100"))
    found = {}
    for ref in pin_refs(pulls):
        text = gh(f"repos/{REPO}/contents/{PIN_FILE}?ref={ref}", raw=True)
        for key, name_form in (("FIXTURE", FIXTURE_NAME), ("SOUND_DB", SOUND_NAME)):
            pin = parse_pin(text, key)
            if pin is None:
                log(f"{ref}: {PIN_FILE} names no {key}")
            elif not valid_pin(pin, name_form):
                log(f"{ref}: {key} pin {pin[0]} {pin[1]} is not a file this copies; skipped")
            else:
                found.setdefault(pin, ref)
    return found


def local_sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


# Runs on a guest: $1 is the fixture name. The runner account must read it.
GUEST_PRESENT = r"""
runuser -u runner -- test -r FIXTURE_DIR/"$1" && echo present || echo missing
"""

# Runs on a guest before the upload: a new guest has no store yet.
GUEST_STORE_READY = r"""
install -d -o root -g runner -m 0750 GUEST_STORE
"""

# Runs on a guest after the upload: $1 name, $2 sha256. The copy is checked
# before it takes the pin's name, and the runner account must be able to read it.
GUEST_FILL = r"""
set -euo pipefail
cd GUEST_STORE
echo "$2  .$1.partial" | sha256sum --check --quiet
chown root:runner ".$1.partial"
chmod 0440 ".$1.partial"
mv -n ".$1.partial" "$1"
rm -f ".$1.partial"
mkdir -p FIXTURE_DIR
ln -sfn GUEST_STORE/"$1" FIXTURE_DIR/"$1"
runuser -u runner -- test -r FIXTURE_DIR/"$1"
"""

HYLOZOIST_PRESENT = r"""
test -r FIXTURE_DIR/"$1" && echo present || echo missing
"""

HYLOZOIST_FILL = r"""
set -euo pipefail
cd FIXTURE_DIR
echo "$2  $1.partial" | sha256sum --check --quiet
mv -n "$1.partial" "$1"
rm -f "$1.partial"
test -r "$1"
"""

CLUSTER_STORE_READY = r"""
install -d -o root -g barnrunner -m 0750 CLUSTER_STORE
"""

CLUSTER_PRESENT = r"""
runuser -u barnrunner -- test -r CLUSTER_STORE/"$1" && echo present || echo missing
"""

CLUSTER_FILL = r"""
set -euo pipefail
cd CLUSTER_STORE
echo "$2  .$1.partial" | sha256sum --check --quiet
chown root:barnrunner ".$1.partial"
chmod 0440 ".$1.partial"
mv -n ".$1.partial" "$1"
rm -f ".$1.partial"
runuser -u barnrunner -- test -r CLUSTER_STORE/"$1"
"""


def remote(script):
    for key, value in (("GUEST_STORE", GUEST_STORE), ("CLUSTER_STORE", CLUSTER_STORE), ("FIXTURE_DIR", FIXTURE_DIR)):
        script = script.replace(key, value)
    return script


def guest_ssh(port, args, script):
    return run(SSH + ["-J", MONGOOSE_HOST, "-p", str(port), "root@127.0.0.1", "bash", "-s", "--", *args],
               remote(script))


def guest_missing(guest, name):
    return guest_ssh(GUESTS[guest], [name], GUEST_PRESENT).strip() != "present"


def fill_guest(guest, name, sha, local):
    port = GUESTS[guest]
    guest_ssh(port, [], GUEST_STORE_READY)
    run(SCP + ["-J", MONGOOSE_HOST, "-P", str(port), str(local),
               f"root@127.0.0.1:{GUEST_STORE}/.{name}.partial"])
    guest_ssh(port, [name, sha], GUEST_FILL)
    log(f"{guest}: {name} installed")


def hylozoist_wsl(args, script):
    return run(SSH + [HYLOZOIST, "wsl", "-d", "Debian", "--", "bash", "-s", "--", *args], remote(script))


def hylozoist_missing(name):
    return hylozoist_wsl([name], HYLOZOIST_PRESENT).strip() != "present"


def fill_hylozoist(name, sha, local):
    run(SCP + [str(local), f"{HYLOZOIST}:{LOCAL_DIR.as_posix()}/{name}.partial"])
    hylozoist_wsl([name, sha], HYLOZOIST_FILL)
    log(f"hylozoist: {name} installed")


def cluster_ssh(args, script):
    return run(SSH + [CLUSTER, "bash", "-s", "--", *args], remote(script))


def cluster_missing(name):
    return cluster_ssh([name], CLUSTER_PRESENT).strip() != "present"


def fill_cluster(name, sha, local):
    cluster_ssh([], CLUSTER_STORE_READY)
    run(SCP + [str(local), f"{CLUSTER}:{CLUSTER_STORE}/.{name}.partial"])
    cluster_ssh([name, sha], CLUSTER_FILL)
    log(f"cluster: {name} installed")


def sync(copy):
    status = 0
    for (path, sha), ref in pins().items():
        name = path.rpartition("/")[2]
        local = LOCAL_DIR / name
        steps = []
        # Hylozoist first: it runs a pull request's comparison, which comes
        # before the merge queue's on the guests.
        hosts = [("cluster", cluster_missing, fill_cluster)]
        if not SOUND_NAME.fullmatch(name):
            hosts.insert(0, ("hylozoist", hylozoist_missing, fill_hylozoist))
            hosts += [(guest, functools.partial(guest_missing, guest), functools.partial(fill_guest, guest))
                      for guest in GUESTS]
        unreachable = False
        for label, missing, fill in hosts:
            # A host that is off keeps none of the others from their copy.
            try:
                if missing(name):
                    steps.append((label, functools.partial(fill, name, sha, local)))
            except FAILED as error:
                log(f"{name}: could not check {label}: {reason(error)}")
                unreachable = True
                status = 1
        if not steps:
            log(f"{name} (pinned by {ref}): on every host" + (" that answered" if unreachable else ""))
            continue
        log(f"{name} (pinned by {ref}): missing on " + "; ".join(label for label, _ in steps))
        if not copy:
            status = 1
            continue
        if not local.exists():
            log(f"{name}: {local} is not on the workstation; nothing to copy")
            status = 1
            continue
        if local_sha256(local) != sha:
            log(f"{name}: {local} does not match the pinned SHA-256 {sha}; not copied")
            status = 1
            continue
        for label, step in steps:
            try:
                step()
            except FAILED as error:
                log(f"{name}: copy to {label} failed: {reason(error)}")
                status = 1
    return status


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("command", choices=("sync", "check"))
    args = parser.parse_args()
    return sync(copy=args.command == "sync")


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
"""Multi-player closed-loop TCP benchmark: Toast vs Barn on the real Mongoose db.

Issue #265. Drives N logged-in TCP connections through the same weighted
command mix the in-process Barn harness uses (engine/mongoose_real_bench_test.go:
look 35 / say 30 / i 10 / @who 10 / home 15), closed-loop per connection
(each connection waits for its command to finish before sending the next),
60 s settle after each level's logins, 2 s warm-up then 8 s measurement per
player level, and reports terminal acknowledgements/s,
p50, p99, p99.9 and max latency. The same code path targets either engine so
the two numbers are apples to apples.

Engines
-------
toast  The pinned WSL Mongoose ToastStunt oracle
       (/root/src/toaststunt-mongoose/build-release/moo, PROMOTE_NUMBERS build),
       launched through the tracked wrapper scripts/run_toast_wsl.sh exactly as
       plans/barn-toast-mongoose-convergence-workstreams.md and
       scripts/benchmark-mongoose.ps1 do. Clients dial the WSL NAT IP
       (`wsl hostname -I`); localhost forwarding into WSL is unreliable.
barn   A Windows bin/barn.exe (build with `go build -o bin/ ./cmd/barn`)
       started with the Mongoose profile config (PROMOTE_NUMBERS=1,
       OUTBOUND_NETWORK=1), listening on 127.0.0.1.

Both engines run on a DISPOSABLE copy of the fixture inside the run directory;
the source fixture is never opened by a server. Path, size and SHA-256 of the
source and of the copy are recorded in run.json. The default port is 7777 =
$network.port so that #0:server_started sees the production shape ($prod()
is "#0 in listeners($network.port)") and activates $sql_utils, exactly like
the in-process harness's stub listener does.

Login (the hard part)
---------------------
Mongoose players have unknown passwords, and the login is a read()-driven
account conversation ($account_login:login). The script needs one wizard
control connection, and it makes its own: before any server starts it runs
the pinned Toast in emergency mode on the DISPOSABLE copy and creates a
`benchboot` account bound to the database's first wizard, with a random
password that exists only for that run. No real credentials are needed.

Setting MONGOOSE_LOGIN_SCRIPT (same contract as
scripts/benchmark-mongoose.ps1: three newline-separated lines -- the
trusted-proxy prelude with a literal {port}, the account username, the
password) uses that existing account instead and skips the offline step.

With the control connection the script mutates the DISPOSABLE copy:

  * computes the roster the Barn harness would pick: players() whose
    .location is > #0, sorted ascending, first N;
  * creates one fresh account per roster player through the database's own
    $account_manager:create_account (argon2 password), sets the account's
    players/default_player to that one player and marks the email verified,
    so `benchp<i>` + password logs straight into player i with no menu;
  * creates a `benchctl` account bound to a wizard OUTSIDE the roster prefix,
    used to re-verify connected_players() after the bench logins;
  * by default applies the in-process harness's repairs to the copy. Reopen
    the sound catalog, supply #36.cloaked and reset a refusing home only
    where $player_start accepts that player. Report each repaired home.
    --no-repair measures the dump as-is.

Trusted-proxy prelude (--proxy):
  immediate  (default) the PROXY line is the first thing on the wire, as a
             real proxy would send it. Verified on the Toast oracle from
             inside WSL (127.0.0.1 is in $server_options.trusted_proxies) and
             on Barn on 127.0.0.1. On an UNTRUSTED connection (Toast reached
             from Windows via the WSL NAT gateway) the server hands the line
             to read() as a bogus username, which costs one "Access Denied";
             the client tolerates exactly one such denial when it sent PROXY.
  auto       wait --banner-wait for the username prompt; send PROXY only if
             none appears (trusted servers ignore the connect-time blank).
             NOTE: Barn currently breaks on a PROXY line that arrives after a
             delay on a trusted connection (#1414:_read -> read() E_INVARG);
             Toast accepts it. Recorded as a Barn delta, so `auto` is not the
             default.
  never      no PROXY line (untrusted connections only).

Per-command completion waits beyond OUTPUTSUFFIX, which can precede a suspended
command's completion. A nonce-bearing out-of-band probe on the disposable copy
acknowledges when the connection's last input task no longer has a task_stack.
Native command dispatch is unchanged. Timing includes the probe round trip and
any polling scheduler delay; command-created background tasks are not included.
The acknowledgement carries no foreground result. Validity and exit status
cover the terminal comparison, and committed-goodput validity is false.

Usage
-----
  python scripts/bench_players.py --engine both --players 1,16 --db CHECKPOINT --sound SOUND --barn-exe bin/barn.exe
  python scripts/bench_players.py --engine toast --players 1,16
  python scripts/bench_players.py --engine barn  --players 1,16 --barn-exe bin/barn.exe
  python scripts/bench_players.py --engine toast --players 1 --warmup 1 --measure 3   # smoke

Outputs <out>/run.json, <out>/report.md, <out>/server.log; default --out is
.tmp/bench_players/<engine>-<UTC timestamp>/ under the repo root.
Offline bootstrap additionally requires current lambdamoo-db-py, whose reader
checks saved task identity/deadlines before accepting Toast's prepared copy.
Changed scheduling aborts preparation and retains both copies and the census.
"""

from __future__ import annotations

import argparse
import datetime as _dt
import hashlib
import json
import os
import random
import re
import shutil
import socket
import statistics
import subprocess
import sys
import threading
import time
import uuid
from dataclasses import dataclass, field
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_DB = REPO_ROOT / "mongoose.db.new"
TOAST_SRC = "/root/src/toaststunt-mongoose-login-20260917"
TOAST_MOO = TOAST_SRC + "/build-release/moo"
WSL_DISTRO = "Debian"

# Same mix and seeds as engine/mongoose_real_bench_test.go.
SHAPES: list[tuple[str, str, int]] = [
    ("look", "look", 35),
    ("say", "say Hello there, this is a benchmark message!", 30),
    ("inventory", "i", 10),
    ("who", "@who", 10),
    ("home", "home", 15),
]
SEED_BASE = 0xBEEF

PREFIX_TAG = "===BP-PREFIX==="
SUFFIX_TAG = "===BP-SUFFIX==="
DONE_TAG = "===BP-DONE==="
PROBE_COMMAND = "#$#bench-terminal"

# Mongoose $account_login prompts (read from the fixture; see run notes).
USERNAME_PROMPT = "Enter your username or email:"
PASSWORD_PROMPT = "Password"
LOGGED_IN_MSG = "Welcome!"
ACCESS_DENIED = "Access Denied"

BENCH_PASSWORD = uuid.uuid4().hex
TRACEBACK_RE = re.compile(r"^#-?\d+:\S.*\(this == #-?\d+\), line \d+")


def utc_stamp() -> str:
    return _dt.datetime.now(_dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def log(msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


# --------------------------------------------------------------------------
# MOO literal parsing (enough for the values this script reads back)
# --------------------------------------------------------------------------


class MooObj(int):
    """An object number (#N) distinct from a plain int."""

    def __repr__(self) -> str:  # pragma: no cover - debugging aid
        return f"#{int(self)}"


class _MooParser:
    def __init__(self, text: str):
        self.s = text
        self.i = 0

    def peek(self) -> str:
        return self.s[self.i] if self.i < len(self.s) else ""

    def ws(self) -> None:
        while self.i < len(self.s) and self.s[self.i] in " \t":
            self.i += 1

    def expect(self, ch: str) -> None:
        self.ws()
        if self.peek() != ch:
            raise ValueError(f"expected {ch!r} at {self.i} in {self.s!r}")
        self.i += 1

    def value(self):
        self.ws()
        c = self.peek()
        if c == "{":
            self.i += 1
            items = []
            self.ws()
            if self.peek() == "}":
                self.i += 1
                return items
            while True:
                items.append(self.value())
                self.ws()
                if self.peek() == ",":
                    self.i += 1
                    continue
                self.expect("}")
                return items
        if c == "[":
            # map [k -> v, ...] or waif [[class = #n, owner = #m]]
            self.i += 1
            self.ws()
            if self.peek() == "[":
                start = self.i - 1  # the outer '[' already consumed
                depth = 1
                while self.i < len(self.s):
                    ch = self.s[self.i]
                    self.i += 1
                    if ch == "[":
                        depth += 1
                    elif ch == "]":
                        depth -= 1
                        if depth == 0:
                            break
                return ("waif", self.s[start : self.i])
            result = {}
            if self.peek() == "]":
                self.i += 1
                return result
            while True:
                k = self.value()
                self.ws()
                if self.s.startswith("->", self.i):
                    self.i += 2
                v = self.value()
                result[k if not isinstance(k, list) else json.dumps(k)] = v
                self.ws()
                if self.peek() == ",":
                    self.i += 1
                    continue
                self.expect("]")
                return result
        if c == '"':
            self.i += 1
            out = []
            while self.i < len(self.s):
                ch = self.s[self.i]
                if ch == "\\" and self.i + 1 < len(self.s):
                    out.append(self.s[self.i + 1])
                    self.i += 2
                    continue
                if ch == '"':
                    self.i += 1
                    return "".join(out)
                out.append(ch)
                self.i += 1
            raise ValueError("unterminated string")
        if c == "#":
            m = re.match(r"#(-?\d+)", self.s[self.i :])
            if not m:
                raise ValueError("bad objnum")
            self.i += m.end()
            return MooObj(int(m.group(1)))
        m = re.match(r"-?\d+\.\d*(?:e[+-]?\d+)?|-?\d+e[+-]?\d+", self.s[self.i :])
        if m:
            self.i += m.end()
            return float(m.group(0))
        m = re.match(r"-?\d+", self.s[self.i :])
        if m:
            self.i += m.end()
            return int(m.group(0))
        m = re.match(r"[A-Za-z_][A-Za-z_0-9]*", self.s[self.i :])
        if m:
            self.i += m.end()
            word = m.group(0)
            if word == "true":
                return True
            if word == "false":
                return False
            return word  # E_PERM etc.
        raise ValueError(f"unexpected {c!r} at {self.i} in {self.s!r}")


def parse_moo(text: str):
    p = _MooParser(text.strip())
    v = p.value()
    p.ws()
    if p.i != len(p.s):
        raise ValueError(f"trailing data in {text!r}")
    return v


# --------------------------------------------------------------------------
# Telnet-stripping line socket
# --------------------------------------------------------------------------

IAC, DONT, DO, WONT, WILL, SB, SE = 255, 254, 253, 252, 251, 250, 240


class LineConn:
    def __init__(self, host: str, port: int, connect_timeout: float = 10.0):
        self.host, self.port = host, port
        self.sock = socket.create_connection((host, port), timeout=connect_timeout)
        self.sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        self.raw = b""
        self.lines: list[str] = []
        self.closed = False
        self._telnet_state = 0  # 0 normal, 1 after IAC, 2 after IAC+option-cmd, 3 in SB

    def close(self) -> None:
        self.closed = True
        try:
            self.sock.close()
        except OSError:
            pass

    def send_line(self, line: str) -> None:
        self.sock.sendall(line.encode("utf-8", "replace") + b"\r\n")

    def _strip_telnet(self, data: bytes) -> bytes:
        out = bytearray()
        st = self._telnet_state
        for b in data:
            if st == 0:
                if b == IAC:
                    st = 1
                else:
                    out.append(b)
            elif st == 1:
                if b == IAC:
                    out.append(b)
                    st = 0
                elif b == SB:
                    st = 3
                elif b in (DO, DONT, WILL, WONT):
                    st = 2
                else:
                    st = 0  # two-byte command
            elif st == 2:
                st = 0  # option byte
            elif st == 3:
                if b == IAC:
                    st = 4
            elif st == 4:
                st = 0 if b == SE else 3
        self._telnet_state = st
        return bytes(out)

    def _fill(self, timeout: float) -> bool:
        """Read one chunk; return False on timeout, raise on EOF."""
        self.sock.settimeout(timeout)
        try:
            chunk = self.sock.recv(65536)
        except socket.timeout:
            return False
        if not chunk:
            raise ConnectionError("server closed connection")
        self.raw += self._strip_telnet(chunk)
        while b"\n" in self.raw:
            line, self.raw = self.raw.split(b"\n", 1)
            self.lines.append(line.rstrip(b"\r").decode("utf-8", "replace"))
        return True

    def read_line(self, deadline: float) -> str | None:
        """Next line, or None once the deadline passes with no complete line."""
        while not self.lines:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                return None
            self._fill(min(remaining, 5.0))
        return self.lines.pop(0)

    def wait_for(self, needles: list[str], timeout: float) -> tuple[str | None, list[str]]:
        """Consume lines until one contains a needle; return (needle, seen)."""
        deadline = time.monotonic() + timeout
        seen: list[str] = []
        while True:
            line = self.read_line(deadline)
            if line is None:
                return None, seen
            seen.append(line)
            for n in needles:
                if n in line:
                    return n, seen

    def drain(self, quiet: float) -> list[str]:
        """Read until nothing arrives for `quiet` seconds."""
        seen: list[str] = []
        while True:
            line = self.read_line(time.monotonic() + quiet)
            if line is None:
                return seen
            seen.append(line)


# --------------------------------------------------------------------------
# Mongoose login and command bracket
# --------------------------------------------------------------------------


@dataclass
class LoginResult:
    player_hint: str
    proxy_sent: bool
    seconds: float
    transcript: list[str] = field(default_factory=list)


def mongoose_login(
    conn: LineConn,
    username: str,
    password: str,
    proxy_line: str | None,
    proxy_mode: str,
    banner_wait: float,
    timeout: float = 45.0,
) -> LoginResult:
    """Drive the $account_login conversation. See the module docstring for
    the three --proxy modes. In `immediate` mode on an UNTRUSTED connection
    the server hands the PROXY line to read() as a username, which costs one
    "Access Denied" before the real attempt; exactly one such denial is
    tolerated when a PROXY line was sent."""
    t0 = time.monotonic()
    transcript: list[str] = []
    proxy_sent = False
    if proxy_mode == "immediate" and proxy_line:
        conn.send_line(proxy_line)
        proxy_sent = True
        hit, seen = conn.wait_for([USERNAME_PROMPT], timeout)
    elif proxy_mode == "auto":
        hit, seen = conn.wait_for([USERNAME_PROMPT], banner_wait)
        transcript += seen
        if hit is None and proxy_line:
            conn.send_line(proxy_line)
            proxy_sent = True
            hit, seen = conn.wait_for([USERNAME_PROMPT], timeout)
    else:  # never
        hit, seen = conn.wait_for([USERNAME_PROMPT], timeout)
    transcript += seen
    if hit is None:
        raise TimeoutError(f"no username prompt for {username}: {transcript[-10:]}")
    conn.send_line(username)
    denials = 0
    while True:
        hit, seen = conn.wait_for([PASSWORD_PROMPT, ACCESS_DENIED], timeout)
        transcript += seen
        if hit == PASSWORD_PROMPT:
            break
        if hit == ACCESS_DENIED and proxy_sent and denials == 0:
            denials += 1  # the PROXY line was consumed as a bogus username
            continue
        raise RuntimeError(f"no password prompt for {username}: {transcript[-10:]}")
    conn.send_line(password)
    hit, seen = conn.wait_for([LOGGED_IN_MSG, ACCESS_DENIED, USERNAME_PROMPT], timeout)
    transcript += seen
    if hit != LOGGED_IN_MSG:
        raise RuntimeError(f"login failed for {username}: {transcript[-10:]}")
    return LoginResult(username, proxy_sent, time.monotonic() - t0, transcript)


def arm_bracket(conn: LineConn) -> None:
    # Welcome precedes switch_player in Mongoose and can precede a suspension.
    # Inputs sent in that gap are still login input. Synchronize with the native
    # brackets rather than assuming the early welcome text means readiness.
    deadline = time.monotonic() + 30.0
    while (remaining := deadline - time.monotonic()) > 0:
        conn.send_line(f"OUTPUTPREFIX {PREFIX_TAG}")
        conn.send_line(f"OUTPUTSUFFIX {SUFFIX_TAG}")
        if bracketed(conn, "look", min(1.0, remaining)) is not None:
            return
    raise TimeoutError("connection did not establish output brackets after login")


def bracketed(conn: LineConn, line: str, timeout: float) -> list[str] | None:
    """Send one command line; return the lines between prefix and suffix
    (None on timeout). Lines outside the bracket (async output) are dropped."""
    conn.send_line(line)
    deadline = time.monotonic() + timeout
    inside = False
    body: list[str] = []
    while True:
        got = conn.read_line(deadline)
        if got is None:
            return None
        if got == PREFIX_TAG:
            inside = True
            body = []
            continue
        if got == SUFFIX_TAG and inside:
            return body
        if inside:
            body.append(got)


def completed_command(conn: LineConn, line: str, timeout: float,
                      task_ids: list[int] | None = None) -> list[str] | None:
    """Wait for the command's terminal acknowledgement, retaining post-yield output."""
    nonce = uuid.uuid4().hex
    conn.send_line(line)
    deadline = time.monotonic() + timeout
    inside = False
    probing = False
    body: list[str] = []
    while True:
        got = conn.read_line(deadline)
        if got is None:
            return None
        if got == PREFIX_TAG:
            inside = True
            continue
        if got == SUFFIX_TAG:
            if inside and not probing:
                conn.send_line(f"{PROBE_COMMAND} {nonce}")
                probing = True
            continue
        if got.startswith(DONE_TAG + " "):
            fields = got.split()
            if probing and len(fields) in (2, 4) and fields[1] == nonce:
                if task_ids is not None and len(fields) == 4:
                    task_ids.extend(int(field) for field in fields[2:])
                return body
            continue
        if inside:
            body.append(got)


class ControlEvalError(RuntimeError):
    """A failed eval retains all native output, including before background noise."""
    def __init__(self, message, output):
        super().__init__(message)
        self.native_output = list(output)


class Control:
    """A logged-in wizard connection used for eval."""

    def __init__(self, conn: LineConn):
        self.conn = conn
        self._seq = 0
        arm_bracket(conn)

    def eval(self, code: str, timeout: float = 60.0, allow_no_result: bool = False):
        """Evaluate MOO statements whose LAST statement is `return EXPR;`.

        Uses `;;` (statement mode; a single `;` wraps only the first statement
        in `return ...;`). The returned value is tagged with a per-call nonce
        because a builtin that suspends the task (Toast's sqlite_execute does)
        makes the server print the OUTPUTSUFFIX at suspension and the `=> `
        result line afterwards, outside the bracket; the nonce lets us wait for
        exactly this call's result and ignore stale ones. Eval output lines are
        truncated by the world's formatter (observed near 1000 chars in the
        gameplay checkpoint), so keep results compact. Invalid or truncated
        literals raise ControlEvalError with the complete received output.
        Returns (value, lines) where value is None only when allow_no_result
        and the eval raised (Mongoose's #0:handle_uncaught_error swallows the
        traceback, so a failed eval is an empty bracket).
        """
        flat = " ".join(ln.strip() for ln in code.strip().splitlines() if ln.strip())
        head, sep, tail = flat.rpartition("return ")
        if not sep or not tail.endswith(";"):
            raise ValueError(f"eval code must end with `return EXPR;`: {flat[:80]!r}")
        self._seq += 1
        nonce = f"bp{self._seq}"
        cmd = f';; {head}return {{"{nonce}", {tail[:-1]}}};'
        marker = f'=> {{"{nonce}", '
        body = bracketed(self.conn, cmd, timeout)
        if body is None:
            raise TimeoutError(f"eval timed out: {flat[:80]}")
        result_line = next((ln for ln in body if ln.startswith(marker)), None)
        if result_line is None:
            # Either the task suspended (result still to come) or it raised
            # (no result ever). Wait a bounded time for the tagged line.
            deadline = time.monotonic() + (timeout if allow_no_result is False else 3.0)
            while result_line is None:
                ln = self.conn.read_line(deadline)
                if ln is None:
                    break
                body.append(ln)
                if ln.startswith(marker):
                    result_line = ln
        if result_line is None:
            if allow_no_result:
                return None, body
            raise ControlEvalError(f"eval produced no result: {flat[:80]!r} -> {body[-8:]}", body)
        try:
            tagged = parse_moo(result_line[3:])
            return tagged[1], body
        except (ValueError, IndexError, TypeError) as error:
            raise ControlEvalError(
                f"eval result could not be parsed ({type(error).__name__}); "
                "the server may have truncated it; use smaller result values", body
            ) from None

    def close(self) -> None:
        self.conn.close()


# --------------------------------------------------------------------------
# Servers
# --------------------------------------------------------------------------


def wait_port(host: str, port: int, timeout: float, proc: subprocess.Popen) -> float:
    t0 = time.monotonic()
    while time.monotonic() - t0 < timeout:
        if proc.poll() is not None:
            raise RuntimeError(f"server exited early with code {proc.returncode}")
        try:
            with socket.create_connection((host, port), timeout=1.0):
                return time.monotonic() - t0
        except OSError:
            time.sleep(0.25)
    raise TimeoutError(f"server did not listen on {host}:{port} within {timeout}s")


def install_completion_probe(ctl: Control) -> str:
    """Extend only the disposable listener's OOB hook; preserve normal dispatch."""
    verb = "__bench_terminal_" + uuid.uuid4().hex
    helper = [
        'input_task = queue_info(player)["last_input_task_id"];',
        'nonce = args[1];',
        # Always enter the runtime scheduler, even when the OOB handler sees a
        # terminal state: a resumed command may still be sending its traceback.
        # Barn serializes resumed and forked slices in separate scheduler batches;
        # the acknowledgement relies on that ordering through output flushing.
        'fork (0)',
        "while (input_task > 0 && typeof(`task_stack(input_task) ! E_INVARG') == LIST)",
        'suspend(0);',
        'endwhile',
        f'notify(player, "{DONE_TAG} " + nonce + " " + tostr(input_task) + " " + tostr(task_id()));',
        'endfork',
        'return 0;',
    ]
    gate = [
        f'if (length(args) == 2 && args[1] == "{PROBE_COMMAND}")',
        f'return #0:{verb}(args[2]);',
        'endif',
    ]
    helper_literal = "{" + ", ".join(json.dumps(line) for line in helper) + "}"
    gate_literal = "{" + ", ".join(json.dumps(line) for line in gate) + "}"
    value, _ = ctl.eval(f'''
        original = verb_code(#0, "do_out_of_band_command");
        add_verb(#0, {{player, "xd", "{verb}"}}, {{"this", "none", "this"}});
        errors = set_verb_code(#0, "{verb}", {helper_literal});
        if (errors != {{}}) raise(E_INVARG, toliteral(errors)); endif
        errors = set_verb_code(#0, "do_out_of_band_command", {{@{gate_literal}, @original}});
        if (errors != {{}}) raise(E_INVARG, toliteral(errors)); endif
        return 1;
    ''')
    if value != 1:
        raise RuntimeError("could not install terminal command completion probe")
    return verb


def extract_world_files(archive: Path, run_dir: Path) -> None:
    """Extract the world archive where the servers will read it. Its executables
    are Linux programs and some are symlinks, so off Linux it is unpacked inside WSL."""
    if sys.platform == "linux":
        subprocess.run(["tar", "-xf", str(archive), "-C", str(run_dir)], check=True)
        return
    archive_wsl = wsl("wslpath", "-u", archive.as_posix()).strip()
    run_dir_wsl = wsl("wslpath", "-u", run_dir.as_posix()).strip()
    wsl("tar", "-xf", archive_wsl, "-C", run_dir_wsl, timeout=3600.0)


def wsl(*args: str, timeout: float = 60.0) -> str:
    cmd = ["wsl.exe", "-d", WSL_DISTRO, "-u", "root", "-e", *args]
    return subprocess.run(cmd, capture_output=True, text=True, timeout=timeout, check=True).stdout


# Open a pidfd before inspecting /proc so PID reuse between verification and
# signalling cannot target a replacement process. No port-based discovery.
STOP_OWNED_TOAST = r'''
import os, signal, sys
from pathlib import Path
pid, executable, database = int(sys.argv[1]), sys.argv[2], sys.argv[3]
try:
    fd = os.pidfd_open(pid)
except ProcessLookupError:
    sys.exit(0)
try:
    try:
        argv = Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0")
        actual_exe = os.readlink(f"/proc/{pid}/exe")
    except (FileNotFoundError, ProcessLookupError):
        sys.exit(0)
    if (actual_exe == os.path.realpath(executable) and len(argv) >= 3
            and os.fsdecode(argv[1]) == database
            and os.fsdecode(argv[2]) == database + ".new"):
        try:
            signal.pidfd_send_signal(fd, signal.SIGTERM)
        except ProcessLookupError:
            pass
    else:
        raise RuntimeError("recorded Toast PID no longer matches this run; refusing to signal")
finally:
    os.close(fd)
'''


class Server:
    engine: str
    host: str
    identity: dict

    def start(self) -> float:  # returns seconds until listening
        raise NotImplementedError

    def stop(self) -> None:
        raise NotImplementedError


class ToastServer(Server):
    engine = "toast"
    local = False
    bootstrap_password = None

    def __init__(self, run_dir: Path, db_copy: Path, port: int, *, local: bool = False,
                 exe: Path | None = None):
        self.run_dir, self.db_copy, self.port = run_dir, db_copy, port
        self.pid_file = run_dir / f"toast-{uuid.uuid4().hex}.pid"
        self.local = local
        if local:
            if {name for _, name in socket.if_nameindex()} != {"lo"}:
                raise RuntimeError("local Toast requires a loopback-only network namespace")
            self.db_wsl = str(db_copy.resolve())
            self.host = "127.0.0.1"
            self.proc = self.observer = self.log_file = None
            binary = (exe or Path(TOAST_MOO)).resolve()
            self.identity = {
                "executable": str(binary), "executable_sha256": sha256_file(binary),
                "source_commit": subprocess.check_output(
                    ["git", "-C", str(binary.parent), "rev-parse", "HEAD"], text=True).strip(),
                "host": self.host,
            }
            return
        self.db_wsl = wsl("wslpath", "-u", db_copy.resolve().as_posix()).strip()
        self.wrapper_wsl = wsl("wslpath", "-u", (REPO_ROOT / "scripts" / "run_toast_wsl.sh").as_posix()).strip()
        self.proc: subprocess.Popen | None = None
        self.observer: subprocess.Popen | None = None
        self.log_file = None
        self.host = wsl("hostname", "-I").strip().split()[0]
        sha_line = wsl("sha256sum", TOAST_MOO).strip()
        commit = wsl("git", "-C", TOAST_SRC, "rev-parse", "HEAD").strip()
        self.identity = {
            "executable": TOAST_MOO,
            "executable_sha256": sha_line.split()[0] if sha_line else None,
            "source_commit": commit,
            "wrapper": self.wrapper_wsl,
            "wsl_distro": WSL_DISTRO,
            "host": self.host,
        }

    def start(self) -> float:
        self.log_file = open(self.run_dir / "server.log", "ab")
        if self.local:
            # 'continue' boots this process with its loaded timers. A save and
            # reload here can narrow far-future deadlines or resume tasks.
            cmd = [self.identity["executable"], "-e", "-O", "-4", self.host, "--no-ipv6",
                   self.db_wsl, self.db_wsl + ".new", str(self.port)]
            self.identity["command"] = cmd
            self.proc = subprocess.Popen(cmd, cwd=str(self.run_dir), stdin=subprocess.PIPE,
                                         stdout=subprocess.DEVNULL, stderr=self.log_file)
            with self.proc.stdin as stream:
                stream.write(toast_bootstrap(self.bootstrap_password, "continue").encode("ascii"))
            return wait_port(self.host, self.port, 180.0, self.proc)
        db_win = str(self.db_copy).replace("\\", "/")
        pid_wsl = wsl("wslpath", "-u", self.pid_file.resolve().as_posix()).strip()
        hosts = self.run_dir / "hosts"
        hosts_wsl = wsl("wslpath", "-u", hosts.as_posix()).strip()
        wsl("cp", "/etc/hosts", hosts_wsl)
        cmd = [
            "wsl.exe", "-d", WSL_DISTRO, "-u", "root", "-e",
            "env", f"TOAST_MOO={TOAST_MOO}",
            "bash", "-c",
            'set -euo pipefail; printf "%s" "$$" > "$1"; shift; exec "$@"',
            "bench-toast", pid_wsl, "unshare", "--mount", "--propagation", "private", "bash", "-c",
            'set -euo pipefail; mount --bind "$1" /etc/hosts; shift; exec "$@"',
            "bench-hosts", hosts_wsl, "bash", self.wrapper_wsl, db_win, str(self.port),
        ]
        self.identity["command"] = cmd
        self.proc = subprocess.Popen(
            cmd, cwd=str(self.run_dir), stdin=subprocess.DEVNULL,
            stdout=self.log_file, stderr=subprocess.STDOUT,
        )
        return wait_port(self.host, self.port, 180.0, self.proc)

    def observe(self, executable: str) -> None:
        wrapper = REPO_ROOT / "scripts" / "observe_toast_outcomes.py"
        wrapper_wsl = str(wrapper) if self.local else wsl("wslpath", "-u", wrapper.as_posix()).strip()
        pid = str(self.proc.pid) if self.local else self.pid_file.read_text(encoding="ascii").strip()
        prefix = [] if self.local else ["wsl.exe", "-d", WSL_DISTRO, "-u", "root", "--exec"]
        if not pid.isdecimal() or int(pid) <= 1:
            raise RuntimeError("invalid recorded Toast PID")
        path = self.run_dir / "toast-outcomes.txt"
        with path.open("wb") as out, (self.run_dir / "toast-outcomes.err").open("wb") as err:
            self.observer = subprocess.Popen(
                [*prefix, "python3", wrapper_wsl,
                 executable, pid, self.identity["executable"], self.db_wsl],
                stdin=subprocess.PIPE, stdout=out, stderr=err)
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline and self.observer.poll() is None:
            with path.open(encoding="ascii") as events:
                if events.readline() == "READY\n":
                    self.identity["native_outcome_observer"] = executable
                    return
            time.sleep(0.025)
        raise RuntimeError(f"Toast observer failed to attach. See {self.run_dir / 'toast-outcomes.err'}")

    def stop(self) -> None:
        try:
            if self.observer is not None:
                self.observer.stdin.close()
                if self.observer.wait(timeout=10):
                    raise RuntimeError("Toast outcome observer failed or lost records")
        finally:
            self.stop_server()

    def stop_server(self) -> None:
        try:
            if not self.local and self.pid_file.is_file():
                pid = self.pid_file.read_text(encoding="ascii").strip()
                if not pid.isdecimal() or int(pid) <= 1:
                    raise RuntimeError("invalid recorded Toast PID")
                wsl("python3", "-c", STOP_OWNED_TOAST, pid, TOAST_MOO, self.db_wsl)
        finally:
            if self.proc is not None and self.proc.poll() is None:
                self.proc.terminate()
                try:
                    self.proc.wait(10)
                except subprocess.TimeoutExpired:
                    self.proc.kill()
                    self.proc.wait()
            if self.log_file:
                self.log_file.close()


class BarnServer(Server):
    engine = "barn"

    def __init__(self, run_dir: Path, db_copy: Path, port: int, exe: Path, observe: bool = False,
                 no_outbound: bool = False):
        self.no_outbound = no_outbound
        self.bootstrap_password = None
        profile = "mongoose-outbound-off" if no_outbound else "mongoose-outbound-on"
        self.profile_id = ("barn-linux-" if sys.platform == "linux" else "barn-windows-") + profile
        self.config = REPO_ROOT / "profiles" / "barn" / (profile + ".conf")
        self.run_dir, self.db_copy, self.port, self.exe = run_dir, db_copy, port, exe.resolve()
        self.proc: subprocess.Popen | None = None
        self.log_file = None
        self.host = "127.0.0.1"
        self.observe = observe
        head = subprocess.run(["git", "-C", str(REPO_ROOT), "rev-parse", "HEAD"],
                              capture_output=True, text=True).stdout.strip()
        dirty = subprocess.run(["git", "-C", str(REPO_ROOT), "status", "--porcelain",
                                "--untracked-files=no"], capture_output=True, text=True).stdout
        self.identity = {
            "executable": str(self.exe),
            "executable_sha256": sha256_file(self.exe),
            "git_head": head,
            "git_tracked_dirty": bool(dirty.strip()),
            "config": str(self.config),
            "host": self.host,
        }

    def start(self) -> float:
        self.log_file = open(self.run_dir / "server.log", "ab")
        cmd = [
            str(self.exe),
            "serve",
            "--db", str(self.db_copy),
            "--listen", f"tcp://{self.host}:{self.port}",
            "--checkpoint-interval", "0",
            "--config", str(self.config),
            "--promote-numbers",
            "--profile-id", self.profile_id,
            "--profile-manifest", str(self.run_dir / "profile.json"),
            "--log-dir", str(self.run_dir / "logs"),
            "--debug-addr", "127.0.0.1:0",
        ]
        if self.no_outbound:
            cmd.extend(["--no-outbound", "--loopback-moo-listeners"])
        if self.observe or os.environ.get("BARN_RUNTIME_DIAGNOSTICS") == "1":
            cmd += ["--log-level", "debug"]
        env = os.environ.copy()
        if self.observe:
            env["BARN_RUNTIME_DIAGNOSTICS"] = "1"
        if self.bootstrap_password:
            env["BARN_BENCH_BOOT"] = self.bootstrap_password
            cmd[1:1] = ["-test.run=^TestMongooseTCP$", "-test.timeout=0", "--"]
        self.identity["command"] = cmd
        self.proc = subprocess.Popen(
            cmd, cwd=str(self.run_dir), stdin=subprocess.DEVNULL,
            stdout=self.log_file, stderr=subprocess.STDOUT, env=env,
        )
        return wait_port(self.host, self.port, 180.0, self.proc)

    def stop(self) -> None:
        if self.proc is not None and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
        if self.log_file:
            self.log_file.close()


# --------------------------------------------------------------------------
# Snapshot repair (mirrors engine/mongoose_real_bench_test.go)
# --------------------------------------------------------------------------

REPAIR_CODE = """
sql = #2585.sql;
for x in ($sql_utils.databases)
  if (x.name == sql.name && x:is_open())
    #2585.sql = x;
  endif
endfor
cloaked = `property_info(#36, "cloaked") ! E_PROPNF => add_property(#36, "cloaked", 0, {#36, "r"})';
if (#2585.sql:is_open())
  sqlite_execute(#2585.sql.handle, "CREATE TABLE IF NOT EXISTS assets (asset_location TEXT, duration REAL);", {});
endif
return {#2585.sql:is_open() != 0, length($sql_utils.databases), sqlite_handles(), $prod(), cloaked};
"""


def apply_repair(ctl: Control) -> dict:
    """Poll until $sql_utils has opened the sound database (it opens from forked
    tasks after #0:server_started), then apply the two wizard repairs."""
    last = None
    for attempt in range(60):
        # During the first seconds after boot the registry waifs are still
        # being opened by forked tasks and the eval can raise; keep polling.
        value, body = ctl.eval(REPAIR_CODE, allow_no_result=True)
        last = {"attempt": attempt + 1,
                "value": value if not isinstance(value, list) else [str(v) if isinstance(v, MooObj) else v for v in value],
                "raw": body[-3:]}
        if isinstance(value, list) and value and value[0] == 1:
            return last
        time.sleep(0.5)
    return last or {}


ROSTER_PAGE = 50  # players per eval; the first wizard's eval output is cut near 1000 chars


def compute_roster(ctl: Control) -> list[dict]:
    """Players with location > #0 (the Barn harness rule), ascending by objnum.
    Fetched compactly ({obj, wizard} pairs, paged); names and locations are
    filled in later only for the players the run actually uses. players() can
    shrink between pages while the world runs, so each page clamps its range
    to its own snapshot and entries are de-duplicated by object."""
    count, _ = ctl.eval("return length(players());")
    entries: dict[int, dict] = {}
    for start in range(1, int(count) + 1, ROSTER_PAGE):
        stop = start + ROSTER_PAGE - 1
        code = f"""
        r = {{}};
        ps = players();
        for p in ({start} <= length(ps) ? ps[{start}..min({stop}, length(ps))] | {{}})
          loc = `p.location ! ANY => #-1';
          if (toint(loc) > 0)
            r = {{@r, {{p, p.wizard}}}};
          endif
        endfor
        return r;
        """
        value, _ = ctl.eval(code, timeout=120.0)
        if not isinstance(value, list):
            raise RuntimeError(f"roster eval returned {value!r}")
        for p, wiz in value:
            entries[int(p)] = {"obj": int(p), "wizard": bool(wiz)}
    return [entries[obj] for obj in sorted(entries)]


def describe_players(ctl: Control, entries: list[dict]) -> None:
    """Fill name/location/programmer for the given roster entries in place."""
    for start in range(0, len(entries), 40):
        chunk = entries[start : start + 40]
        objs = ", ".join(f"#{e['obj']}" for e in chunk)
        code = f"""
        r = {{}};
        for p in ({{{objs}}})
          r = {{@r, {{p.name, `p.location ! ANY => #-1', p.programmer}}}};
        endfor
        return r;
        """
        value, _ = ctl.eval(code)
        if not isinstance(value, list) or len(value) != len(chunk):
            raise RuntimeError(f"describe eval returned {value!r}")
        for e, (name, loc, prog) in zip(chunk, value):
            e["name"], e["location"], e["programmer"] = name, int(loc), bool(prog)


def create_account(ctl: Control, username: str, password: str, player: int) -> dict:
    code = f"""
    am = $account_manager;
    a = am:create_account("", "{username}", "{password}");
    a.players = {{#{player}}};
    a.default_player = #{player};
    a.email_verified = 1;
    return {{a.username, a.players, a:default_player(), a.email_verified, a:validate_password("{password}")}};
    """
    value, body = ctl.eval(code, timeout=60.0)
    ok = isinstance(value, list) and len(value) == 5 and int(value[2]) == player and value[4] in (1, True)
    if not ok:
        raise RuntimeError(f"account {username} for #{player} not usable: {value!r} {body[-5:]}")
    return {"username": username, "player": player}


# --------------------------------------------------------------------------
# Load generation
# --------------------------------------------------------------------------


@dataclass
class ShapeStat:
    ok: int = 0
    fail: int = 0
    total_lat: float = 0.0
    traceback_lines: int = 0


@dataclass
class PlayerStat:
    shapes: list[ShapeStat]
    lats: list[float] = field(default_factory=list)
    broken: str | None = None
    fail_samples: list[str] = field(default_factory=list)
    task_samples: list[tuple[int, int, float]] = field(default_factory=list)


def pick_shape(rng: random.Random, total_weight: int) -> int:
    x = rng.randrange(total_weight)
    for j, (_, _, w) in enumerate(SHAPES):
        if x < w:
            return j
        x -= w
    return len(SHAPES) - 1


class BarnCompletions:
    """One outstanding physical input per distinct roster player, no OOB polling task."""

    def __init__(self, source, players: list[int]):
        if len(set(players)) != len(players):
            raise ValueError("native measurement requires distinct players")
        self.players = players
        self.source = source
        source.seek(0, os.SEEK_END)  # ignore login and initial probe commands
        self.partial = b""
        self.lock = threading.Lock()
        self.pending = {}
        self.ready = {}
        self.outcomes = {}

    def event(self, event):
        if event.get("msg") != "player command" or event["player"] not in self.players:
            return
        player, command, stage = event["player"], event["command_id"], event["stage"]
        if stage == "received":
            if player in self.pending or player in self.ready:
                raise ValueError(f"overlapping physical inputs for player {player}")
            self.pending[player] = (command, {})
        if player not in self.pending:
            return
        current, roots = self.pending[player]
        if current != command:
            return
        if stage == "task_started":
            roots[event["task_id"]] = None
        elif stage == "task_finished":
            if event["task_id"] not in roots:
                raise ValueError(f"missing task start in command {command}")
            roots[event["task_id"]] = event["state"]
        elif stage == "finished":
            del self.pending[player]
            self.ready[player] = (next(reversed(roots), 0), command)
            if (event["kind"] == "command" and roots
                    and all(state in ("completed", "killed") for state in roots.values())):
                self.outcomes[command] = "aborted" if "killed" in roots.values() else "committed"

    def take(self, player):
        with self.lock:
            if player not in self.ready:
                lines = (self.partial + self.source.read()).split(b"\n")
                self.partial = lines.pop()
                for line in lines:
                    if b'"player command"' in line:
                        self.event(json.loads(line))
            return self.ready.pop(player, None)

    def command(self, player, conn, line, timeout, ids):
        deadline = time.monotonic() + timeout
        body = bracketed(conn, line, timeout)
        if body is None:
            return None
        while time.monotonic() < deadline:
            done = self.take(player)
            if done is not None:
                ids.extend(done)
                return body
            # Keep draining post-suspension output while the command runs.
            tail = conn.read_line(min(deadline, time.monotonic() + 0.002))
            if tail is not None:
                body.append(tail)
        return None


def run_window(conns: list[LineConn], rngs: list[random.Random], stats: list[PlayerStat],
               duration: float, record: bool, cmd_timeout: float,
               native: BarnCompletions | None = None) -> float:
    total_weight = sum(w for _, _, w in SHAPES)
    deadline = time.monotonic() + duration

    def worker(idx: int) -> None:
        conn, rng, st = conns[idx], rngs[idx], stats[idx]
        while time.monotonic() < deadline and st.broken is None:
            sh = pick_shape(rng, total_weight)
            line = SHAPES[sh][1]
            t0 = time.perf_counter()
            task_ids: list[int] = []
            try:
                if native is None:
                    body = completed_command(conn, line, cmd_timeout, task_ids)
                else:
                    body = native.command(native.players[idx], conn, line, cmd_timeout, task_ids)
            except (OSError, ValueError, KeyError) as exc:
                st.broken = f"{SHAPES[sh][0]}: {exc}"
                if record:
                    st.shapes[sh].fail += 1
                break
            lat = time.perf_counter() - t0
            if body is None:
                if record:
                    st.shapes[sh].fail += 1
                target = "native command completion" if native else "terminal acknowledgement"
                st.broken = f"{SHAPES[sh][0]}: no {target} within {cmd_timeout}s"
                if record and len(st.fail_samples) < 5:
                    st.fail_samples.append(st.broken)
                break
            if not record:
                continue
            ss = st.shapes[sh]
            ss.ok += 1
            ss.total_lat += lat
            st.lats.append(lat)
            input_id, marker_id = task_ids or (0, 0)
            st.task_samples.append((input_id, marker_id, lat))
            ss.traceback_lines += sum(1 for ln in body if TRACEBACK_RE.match(ln))

    threads = [threading.Thread(target=worker, args=(i,), daemon=True) for i in range(len(conns))]
    t_start = time.monotonic()
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    return time.monotonic() - t_start


def percentile(sorted_vals: list[float], q: float) -> float:
    if not sorted_vals:
        return 0.0
    idx = min(int(q * len(sorted_vals)), len(sorted_vals) - 1)
    return sorted_vals[idx]


def toast_outcomes(path: Path, markers: dict[int, int]) -> dict[int, str]:
    latest: dict[int, int] = {}
    outcomes: dict[int, str] = {}
    seen_markers: set[int] = set()
    with path.open(encoding="ascii") as events:
        if events.readline().strip() != "READY":
            raise ValueError("Toast observer was not ready")
        for line in events:
            if line == "incomplete 0\n":
                return outcomes
            label, task, verdict = line.split()
            task_id, code = int(task), int(verdict)
            if label != "outcome" or code not in (0, 1, 2):
                raise ValueError(f"invalid Toast outcome record: {line.strip()}")
            if task_id in markers and code == 0:
                if task_id in seen_markers:
                    raise ValueError(f"reused Toast marker task ID in native stream: {task_id}")
                seen_markers.add(task_id)
                outcome = latest.pop(markers[task_id], None)
                if outcome in (0, 1):
                    outcomes[task_id] = "committed" if outcome == 0 else "aborted"
            latest[task_id] = code
    raise ValueError("Toast observer did not confirm a complete stream")


def barn_outcomes(path: Path, task_ids: set[int]) -> dict[int, str]:
    terminal: dict[int, tuple[int, str]] = {}
    finished = set()
    with path.open(encoding="utf-8") as events:
        for line in events:
            event = json.loads(line)
            if event.get("msg") != "player command":
                continue
            command = event["command_id"]
            if event["stage"] == "task_finished" and event["task_id"] in task_ids:
                terminal[event["task_id"]] = command, event["state"]
            elif event["stage"] == "finished":
                finished.add(command)
    return {task: ("committed" if state == "completed" else "aborted")
            for task, (command, state) in terminal.items()
            if command in finished and state in ("completed", "killed")}


def summarize_commits(result: dict, samples: list, outcomes: dict[int, str], key: int) -> None:
    latencies = sorted(sample[2] for sample in samples if outcomes.get(sample[key]) == "committed")
    aborted = sum(outcomes.get(sample[key]) == "aborted" for sample in samples)
    unknown = len(samples) - len(latencies) - aborted
    result.update({
        "committed": len(latencies),
        "aborted": aborted,
        "unknown_outcomes": unknown,
        "committed_per_s": round(len(latencies) / result["elapsed_s"], 1) if result["elapsed_s"] else None,
        "committed_p50_ms": round(percentile(latencies, 0.50) * 1000, 2) if latencies else None,
        "committed_p99_ms": round(percentile(latencies, 0.99) * 1000, 2) if latencies else None,
    })


def ms(x: float) -> str:
    return f"{x * 1000:.1f} ms"


# --------------------------------------------------------------------------
# Main flow
# --------------------------------------------------------------------------


def load_login_script(port: int) -> tuple[str, str, str] | None:
    """Return the supplied control login, or None when the run makes its own."""
    raw = os.environ.get("MONGOOSE_LOGIN_SCRIPT", "")
    lines = [ln for ln in raw.replace("\r", "").split("\n") if ln.strip()]
    if not lines:
        return None
    if len(lines) != 3:
        sys.exit("MONGOOSE_LOGIN_SCRIPT must hold exactly three non-empty lines: "
                 "PROXY prelude (with {port}), wizard account username, password")
    return lines[0].replace("{port}", str(port)), lines[1], lines[2]


BOOTSTRAP_USER = "benchboot"


def checkpoint_schedule(path: Path) -> list[list]:
    """Read task identity/deadlines through the existing v17 checkpoint reader."""
    from lambdamoo_db.database import MooDatabase
    from lambdamoo_db.reader import Reader

    if not hasattr(Reader, "read_v17_header"):
        raise RuntimeError("offline bootstrap requires current lambdamoo-db-py (Reader.read_v17_header)")
    database = MooDatabase()
    with path.open("r", encoding="latin-1", newline="") as stream:
        reader = Reader(stream, str(path))
        reader.read_version(database)
        if database.version < 17:
            raise RuntimeError("offline bootstrap schedule check requires a v17-or-newer checkpoint")
        reader.read_v17_header(database)
    rows = [["queued", task.id, task.st] for task in database.queuedTasks]
    rows += [["suspended", task.id, task.startTime, task.vm.funcId] for task in database.suspendedTasks]
    rows += [["interrupted", task.id, task.status] for task in database.interruptedTasks]
    return sorted(rows)


def toast_bootstrap(password: str, action: str) -> str:
    if not re.fullmatch("[a-f0-9]{32}", password) or action not in ("quit", "continue"):
        raise ValueError("invalid disposable account bootstrap")
    return (
        ";set_thread_mode(0)\n"
        ";;for p in (players()) if (p.wizard && valid(p.location)) w = p; break; endif endfor "
        f'try $account_manager:create_account("", "{BOOTSTRAP_USER}", "{password}"); except e (ANY) endtry '
        f'a = $account_manager.accounts["{BOOTSTRAP_USER}"]; a.players = {{w}}; a.default_player = w; '
        f'a.email_verified = 1; return {{"bootstrap", a.username, a:validate_password("{password}")}};\n'
        f"{action}\n")


def bootstrap_control_account(run_dir: Path, db_copy: Path, port: int) -> tuple[str, str, str]:
    """Create the control account offline, in the disposable copy only.

    Toast's emergency mode evaluates as the database's first wizard with no
    listener and no login, and saves on `quit`. create_account stores the
    account and then fails looking up the caller's connection, which emergency
    mode does not have, so that error is expected and the stored account is
    finished by hand.
    """
    before = checkpoint_schedule(db_copy)
    password = uuid.uuid4().hex
    script = run_dir / "bootstrap.moo"
    script.write_text(toast_bootstrap(password, "quit"), encoding="ascii", newline="\n")
    try:
        db_wsl = wsl("wslpath", "-u", db_copy.resolve().as_posix()).strip()
        script_wsl = wsl("wslpath", "-u", script.resolve().as_posix()).strip()
        out = wsl("bash", "-c", '"$1" -e "$2" "$2.boot" < "$3" 2>"$2.boot.log"',
                  "bench-bootstrap", TOAST_MOO, db_wsl, script_wsl, timeout=600.0)
        if f'=> {{"bootstrap", "{BOOTSTRAP_USER}", 1}}' not in out:
            raise RuntimeError(f"offline control account was not created: {out[-600:]!r}")
        prepared = Path(str(db_copy) + ".boot")
        after = checkpoint_schedule(prepared)
        (run_dir / "bootstrap-schedule.json").write_text(
            json.dumps({"before": before, "after": after, "preserved": before == after}, indent=2) + "\n",
            encoding="utf-8")
        if before != after:
            raise RuntimeError("offline bootstrap changed saved task scheduling; original copy and rejected .boot output retained")
        prepared.replace(db_copy)
    finally:
        script.unlink(missing_ok=True)
    return f"PROXY TCP4 127.0.0.1 127.0.0.1 40000 {port}", BOOTSTRAP_USER, password


def connect_control(server: Server, proxy: str, user: str, password: str, proxy_mode: str,
                    banner_wait: float, label: str) -> tuple[Control, LoginResult]:
    conn = LineConn(server.host, server.port)
    lr = mongoose_login(conn, user, password, proxy, proxy_mode, banner_wait)
    log(f"{label}: logged in as account {lr.player_hint!r} in {lr.seconds:.2f}s (proxy_sent={lr.proxy_sent})")
    return Control(conn), lr


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--engine", choices=["toast", "barn", "both"], required=True)
    ap.add_argument("--no-outbound", action="store_true",
                    help="disable outbound networking (Toast needs isolated Linux and --in-memory-bootstrap)")
    ap.add_argument("--in-memory-bootstrap", action="store_true",
                    help="create the account at startup using the Barn test binary or Linux Toast emergency mode")
    ap.add_argument("--players", default="1,16", help="comma list of concurrency levels (default 1,16)")
    ap.add_argument("--warmup", type=float, default=2.0, help="warm-up seconds per level (default 2)")
    ap.add_argument("--measure", type=float, default=8.0, help="measure seconds per level (default 8)")
    ap.add_argument("--db", type=Path, default=DEFAULT_DB, help=f"source fixture (default {DEFAULT_DB})")
    ap.add_argument("--sound", type=Path, help="sound catalog to copy into the disposable world's files/sqlite")
    ap.add_argument("--world-files", type=Path,
                    help="tar of production's files/ and executables/ (mongoose-ops local/world_files.py) to"
                         " extract into the disposable world before --sound is copied")
    ap.add_argument("--port", type=int, default=7777, help="listen port; 7777 = $network.port makes $prod() true")
    ap.add_argument("--out", type=Path, default=None, help="run directory (default .tmp/bench_players/<engine>-<ts>)")
    ap.add_argument("--barn-exe", type=Path, default=REPO_ROOT / "bin" / "barn.exe")
    ap.add_argument("--barn-native", action="store_true",
                    help="Barn only: pace TCP inputs by native command completion instead of a scheduled probe")
    ap.add_argument("--toast-outcome-observer", help="absolute WSL path to the compiled native outcome observer")
    ap.add_argument("--toast-exe", type=Path, help="Linux Toast build in a source checkout for --in-memory-bootstrap")
    ap.add_argument("--no-repair", action="store_true", help="skip harness snapshot repairs")
    ap.add_argument("--proxy", choices=["immediate", "auto", "never"], default="immediate",
                    help="when to send the PROXY prelude: immediate (default; first bytes on the wire), "
                         "auto (only if no login prompt appears within --banner-wait), never")
    ap.add_argument("--banner-wait", type=float, default=1.5,
                    help="--proxy auto: seconds to wait for the username prompt before sending the PROXY prelude")
    ap.add_argument("--cmd-timeout", type=float, default=30.0, help="per-command completion timeout")
    ap.add_argument("--settle", type=float, default=60.0,
                    help="seconds between a level's logins and its warm-up (default 60): Toast spends its"
                         " first seconds after boot on the database's catch-up work, and a 1-player level"
                         " measured then reads 2-4/s instead of ~70/s")
    ap.add_argument("--keep-db", action="store_true", help="keep the disposable database copy after the run")
    args = ap.parse_args()
    if args.barn_native and args.engine != "barn":
        ap.error("--barn-native requires --engine barn")
    if args.no_outbound and args.engine != "barn" and (sys.platform != "linux" or not args.in_memory_bootstrap):
        ap.error("outbound-off Toast requires Linux with --in-memory-bootstrap")
    if args.in_memory_bootstrap and not args.no_outbound:
        ap.error("--in-memory-bootstrap requires --no-outbound")
    if args.toast_exe and not args.in_memory_bootstrap:
        ap.error("--toast-exe requires --in-memory-bootstrap")
    if args.engine == "both":
        return run_comparison(args)
    return run_engine(args)


def run_comparison(args: argparse.Namespace) -> int:
    """Run each engine from its own copy and retain the paired results."""
    root = (args.out or (REPO_ROOT / ".tmp" / "bench_players" / f"both-{utc_stamp()}")).resolve()
    root.mkdir(parents=True, exist_ok=False)
    engines = {}
    inputs = {}
    for engine in ("toast", "barn"):
        out = root / engine
        engine_args = argparse.Namespace(**(vars(args) | {"engine": engine, "out": out}))
        errors = []
        result = 1
        try:
            result = run_engine(engine_args)
        except (Exception, SystemExit) as exc:
            errors.append(f"{type(exc).__name__}: {exc}")
        report_path = out / "run.json"
        try:
            run = json.loads(report_path.read_text(encoding="utf-8"))
        except (OSError, ValueError) as exc:
            errors.append(f"run.json: {exc}")
            run = {}
        if not isinstance(run, dict):
            errors.append("run.json: expected an engine report object")
            run = {}
        fixture = run.get("fixture") or {}
        source_sha, copy_sha = fixture.get("sha256"), fixture.get("copy_sha256")
        sound_sha = fixture.get("sound", {}).get("sha256")
        world_sha = fixture.get("world_files", {}).get("sha256")
        levels = run.get("levels")
        if (not source_sha or copy_sha != source_sha or (args.sound is not None and not sound_sha)
                or (args.world_files is not None and not world_sha)):
            errors.append("missing or unmatched fixture hashes")
        if not levels:
            errors.append("missing cohort levels")
        if run.get("mix") is None:
            errors.append("missing command mix")
        for key in ("error", "cleanup_error"):
            if run.get(key):
                errors.append(run[key])
        inputs[engine] = {
            "checkpoint_sha256": source_sha,
            "initial_copy_sha256": copy_sha,
            "sound_sha256": sound_sha,
            "world_files_sha256": world_sha,
            "mix": run.get("mix"),
            "levels": levels,
            "roster": [player["obj"] for player in run.get("roster", [])],
        }
        engines[engine] = {
            "exit_code": result,
            "errors": errors,
            "outcome_error": run.get("outcome_error"),
            "identity": run.get("server"),
            "committed_goodput_valid": run.get("committed_goodput_valid", False),
            "prepared_checkpoint_sha256": fixture.get("copy_sha256_after_bootstrap", copy_sha),
            "run": f"{engine}/run.json" if report_path.is_file() else None,
            "report": f"{engine}/report.md" if (out / "report.md").is_file() else None,
            "cohorts": [
                {key: level[key] for key in ("players", "completed_per_s", "p50_ms", "p99_ms",
                                             "completed", "failed", "broken_connections",
                                             "committed", "committed_per_s", "committed_p50_ms",
                                             "committed_p99_ms", "aborted", "unknown_outcomes")
                 if key in level}
                for level in run.get("results", [])
            ],
        }
        if not run or run.get("cleanup_error"):
            break
    finished_both = len(engines) == 2
    inputs_match = finished_both and inputs["toast"] == inputs["barn"]
    complete = finished_both and all(
        record["exit_code"] == 0
        and not record["errors"]
        and record["identity"] is not None
        and [level["players"] for level in record["cohorts"]] == inputs[engine]["levels"]
        and all(not level["failed"] and not level["broken_connections"] for level in record["cohorts"])
        for engine, record in engines.items()
    )
    terminal_valid = inputs_match and complete
    committed_valid = terminal_valid and all(record["committed_goodput_valid"] for record in engines.values())
    comparison = {
        "valid": terminal_valid, "committed_goodput_valid": committed_valid,
        "inputs_match": inputs_match, "inputs": inputs, "engines": engines,
        "settings": {"warmup_s": args.warmup, "measure_s": args.measure, "settle_s": args.settle,
                     "command_timeout_s": args.cmd_timeout, "seed_base": SEED_BASE,
                     "repair": not args.no_repair, "proxy_mode": args.proxy},
    }
    (root / "comparison.json").write_text(json.dumps(comparison, indent=2), encoding="utf-8")
    log(f"wrote {root / 'comparison.json'} (terminal valid={terminal_valid}, committed goodput valid={committed_valid})")
    return int(not terminal_valid or (bool(getattr(args, "toast_outcome_observer", None)) and not committed_valid))


def run_engine(args: argparse.Namespace) -> int:
    levels = sorted({int(x) for x in args.players.split(",") if x.strip()})
    if not levels:
        sys.exit("--players needs at least one level")
    max_level = max(levels)
    supplied_login = load_login_script(args.port)

    # --- fixture -----------------------------------------------------------
    src = args.db.resolve()
    if not src.is_file():
        sys.exit(f"fixture not found: {src}")
    stamp = utc_stamp()
    run_dir = (args.out or (REPO_ROOT / ".tmp" / "bench_players" / f"{args.engine}-{stamp}")).resolve()
    run_dir.mkdir(parents=True, exist_ok=True)
    (run_dir / "files" / "sqlite").mkdir(parents=True, exist_ok=True)
    src_sha = sha256_file(src)
    db_copy = run_dir / "run.db"
    shutil.copy2(src, db_copy)
    copy_sha = sha256_file(db_copy)
    if copy_sha != src_sha:
        sys.exit("disposable copy hash differs from source")
    fixture = {"source_path": str(src), "size_bytes": src.stat().st_size, "sha256": src_sha,
               "copy_path": str(db_copy), "copy_sha256": copy_sha}
    if args.world_files is not None:
        world = args.world_files.resolve()
        if not world.is_file():
            sys.exit(f"world files archive not found: {world}")
        fixture["world_files"] = {"source_path": str(world), "sha256": sha256_file(world),
                                  "size_bytes": world.stat().st_size}
        extract_world_files(world, run_dir)
    if args.sound is not None:
        sound = args.sound.resolve()
        if not sound.is_file():
            sys.exit(f"sound catalog not found: {sound}")
        sound_sha = sha256_file(sound)
        sound_copy = run_dir / "files" / "sqlite" / "sound.sqlite"
        shutil.copy2(sound, sound_copy)
        sound_copy_sha = sha256_file(sound_copy)
        if sound_copy_sha != sound_sha:
            sys.exit("disposable sound catalog hash differs from source")
        fixture["sound"] = {"source_path": str(sound), "sha256": sound_sha,
                            "size_bytes": sound.stat().st_size, "copy_path": str(sound_copy),
                            "copy_sha256": sound_copy_sha}
    log(f"fixture {src} size={fixture['size_bytes']} sha256={src_sha}")
    log(f"run dir {run_dir}")
    record: dict = {
        "issue": 265, "engine": args.engine, "started_utc": stamp, "fixture": fixture,
        "committed_goodput_valid": False,
        "mix": [{"name": n, "line": l, "weight": w} for n, l, w in SHAPES],
        "seed_base": SEED_BASE, "warmup_s": args.warmup, "measure_s": args.measure,
        "levels": levels, "port": args.port, "repair": not args.no_repair, "proxy_mode": args.proxy,
        "python": sys.version,
    }

    server: Server | None = None
    bench_conns: list[LineConn] = []
    observer = getattr(args, "toast_outcome_observer", None)
    direct = getattr(args, "barn_native", False)
    native_outcomes = {}
    collect_outcomes = direct or bool(observer) or (
        args.engine == "barn" and os.environ.get("BARN_RUNTIME_DIAGNOSTICS") == "1")
    samples_by_level = []
    exit_code = 1
    try:
        if args.in_memory_bootstrap:
            ctl_user, ctl_pass = BOOTSTRAP_USER, uuid.uuid4().hex
            proxy_line = f"PROXY TCP4 127.0.0.1 127.0.0.1 40000 {args.port}"
            fixture["control_account"] = "created in memory on the disposable server"
        elif supplied_login is None:
            proxy_line, ctl_user, ctl_pass = bootstrap_control_account(run_dir, db_copy, args.port)
            fixture["control_account"] = "created offline in the copy by Toast emergency mode"
            fixture["copy_sha256_after_bootstrap"] = sha256_file(db_copy)
            log(f"control account {ctl_user!r} created offline in the disposable copy")
        else:
            proxy_line, ctl_user, ctl_pass = supplied_login
            fixture["control_account"] = "MONGOOSE_LOGIN_SCRIPT"
        if args.engine == "toast":
            server = ToastServer(run_dir, db_copy, args.port, local=args.in_memory_bootstrap,
                                 exe=args.toast_exe)
            if args.in_memory_bootstrap:
                server.bootstrap_password = ctl_pass
        else:
            if not args.barn_exe.is_file():
                raise FileNotFoundError(f"barn executable not found: {args.barn_exe} (go build -o bin/ ./cmd/barn)")
            server = BarnServer(run_dir, db_copy, args.port, args.barn_exe, observe=collect_outcomes,
                                no_outbound=args.no_outbound)
            if args.in_memory_bootstrap:
                server.bootstrap_password = ctl_pass
        record["server"] = server.identity
        t_listen = server.start()
        record["listen_after_s"] = round(t_listen, 3)
        log(f"{args.engine} listening on {server.host}:{args.port} after {t_listen:.1f}s")

        # --- control session 1: repair, roster, accounts --------------------
        ctl, lr = connect_control(server, proxy_line, ctl_user, ctl_pass, args.proxy, args.banner_wait, "control")
        record["control_login"] = {"seconds": round(lr.seconds, 3), "proxy_sent": lr.proxy_sent}
        who, _ = ctl.eval("return {player, player.name, player.wizard, $prod(), server_version()};")
        record["control_identity"] = [str(v) if isinstance(v, MooObj) else v for v in who] if isinstance(who, list) else who
        log(f"control identity {record['control_identity']}")
        record["completion_probe"] = install_completion_probe(ctl)
        record["measurement_completion"] = "native" if direct else "scheduled"
        if args.engine == "toast" and observer:
            server.observe(observer)
        if not args.no_repair:
            rep = apply_repair(ctl)
            record["repair_result"] = rep
            home_repair = REPO_ROOT / "engine" / "testdata" / "mongoose_home_repair.moo"
            homes, _ = ctl.eval(home_repair.read_text(encoding="utf-8"))
            if not isinstance(homes, list) or len(homes) != 2 or homes[0] != len(homes[1]):
                raise RuntimeError("unexpected snapshot home repair result")
            record["repaired_homes"] = [int(player) for player in homes[1]]
            log(f"snapshot homes refusing their players repaired: {homes[0]}")
            log(f"snapshot repair {{sound db open, registry size, handles, prod, cloaked}}: {rep.get('value')} (attempt {rep.get('attempt')})")

        roster_all = compute_roster(ctl)
        record["roster_candidates"] = len(roster_all)
        if len(roster_all) < max_level:
            raise RuntimeError(f"only {len(roster_all)} candidate players, need {max_level}")
        roster = roster_all[:max_level]
        roster_objs = {e["obj"] for e in roster}
        ctl_wizard = next((e for e in roster_all if e["wizard"] and e["obj"] not in roster_objs), None)
        if ctl_wizard is None:
            raise RuntimeError("no wizard outside the roster prefix for the benchctl account")
        describe_players(ctl, roster + [ctl_wizard])
        record["roster"] = roster
        log(f"roster ({len(roster_all)} candidates): " + " ".join(f"#{e['obj']}" for e in roster))
        accounts = []
        for i, e in enumerate(roster, start=1):
            accounts.append(create_account(ctl, f"benchp{i}", BENCH_PASSWORD, e["obj"]))
        create_account(ctl, "benchctl", BENCH_PASSWORD, ctl_wizard["obj"])
        record["accounts"] = {"players": accounts, "control_wizard": ctl_wizard}
        log(f"created {len(accounts)} bench accounts + benchctl -> #{ctl_wizard['obj']} ({ctl_wizard['name']})")
        ctl.close()
        time.sleep(1.0)

        # --- per level --------------------------------------------------------
        results = []
        record["results"] = results
        for active in levels:
            log(f"=== level {active} players ===")
            bench_conns = []
            logins = []
            for i in range(active):
                conn = LineConn(server.host, args.port)
                lr = mongoose_login(conn, f"benchp{i + 1}", BENCH_PASSWORD, proxy_line, args.proxy, args.banner_wait)
                arm_bracket(conn)
                if completed_command(conn, "look", args.cmd_timeout) is None:
                    raise TimeoutError(f"benchp{i + 1} did not complete `look`")
                bench_conns.append(conn)
                logins.append({"account": f"benchp{i + 1}", "player": roster[i]["obj"],
                               "seconds": round(lr.seconds, 3), "proxy_sent": lr.proxy_sent})
            log(f"{active} bench connections logged in (avg {statistics.mean(l['seconds'] for l in logins):.2f}s each)")

            # Verify identities from a wizard that is not in the roster.
            ctl, _ = connect_control(server, proxy_line, "benchctl", BENCH_PASSWORD, args.proxy, args.banner_wait, "verify")
            connected, _ = ctl.eval("return connected_players();")
            connected_set = {int(v) for v in connected} if isinstance(connected, list) else set()
            expected = {e["obj"] for e in roster[:active]}
            missing = sorted(expected - connected_set)
            extra = sorted(connected_set - expected - {ctl_wizard["obj"]})
            ctl.close()
            if missing:
                raise RuntimeError(f"roster players not connected after login: {missing}")
            log(f"connected_players() covers roster (extra non-roster players: {extra})")
            time.sleep(args.settle)

            rngs = [random.Random(SEED_BASE + i) for i in range(active)]
            stats = [PlayerStat([ShapeStat() for _ in SHAPES]) for _ in range(active)]
            if direct:
                with (run_dir / "logs" / "latest.jsonl").open("rb") as source:
                    native = BarnCompletions(source, [entry["obj"] for entry in roster[:active]])
                    run_window(bench_conns, rngs, stats, args.warmup, False, args.cmd_timeout, native)
                    elapsed = run_window(bench_conns, rngs, stats, args.measure, True, args.cmd_timeout, native)
                    native_outcomes.update(native.outcomes)
            else:
                run_window(bench_conns, rngs, stats, args.warmup, False, args.cmd_timeout)
                elapsed = run_window(bench_conns, rngs, stats, args.measure, True, args.cmd_timeout)

            completed = sum(s.ok for st in stats for s in st.shapes)
            failed = sum(s.fail for st in stats for s in st.shapes)
            lats = sorted(l for st in stats for l in st.lats)
            shape_rows = []
            for j, (name, _, _) in enumerate(SHAPES):
                ok = sum(st.shapes[j].ok for st in stats)
                fl = sum(st.shapes[j].fail for st in stats)
                tl = sum(st.shapes[j].total_lat for st in stats)
                tb = sum(st.shapes[j].traceback_lines for st in stats)
                shape_rows.append({"shape": name, "ok": ok, "fail": fl,
                                   "avg_ms": round(tl / ok * 1000, 2) if ok else None,
                                   "traceback_lines": tb})
            level_result = {
                "players": active, "elapsed_s": round(elapsed, 3),
                "completed": completed, "failed": failed,
                "completed_per_s": round(completed / elapsed, 1) if elapsed else 0,
                "p50_ms": round(percentile(lats, 0.50) * 1000, 2),
                "p99_ms": round(percentile(lats, 0.99) * 1000, 2),
                "p999_ms": round(percentile(lats, 0.999) * 1000, 2),
                "max_ms": round(lats[-1] * 1000, 2) if lats else None,
                "shapes": shape_rows, "logins": logins,
                "extra_connected": extra,
                "broken_connections": [st.broken for st in stats if st.broken],
            }
            results.append(level_result)
            samples_by_level.append([sample for st in stats for sample in st.task_samples])
            log(f"players={active} terminal={level_result['completed_per_s']}/s count={completed} transport_failed={failed} "
                f"p50={level_result['p50_ms']}ms p99={level_result['p99_ms']}ms p99.9={level_result['p999_ms']}ms max={level_result['max_ms']}ms")
            for row in shape_rows:
                log(f"  shape {row['shape']:<10} ok={row['ok']:<6} fail={row['fail']:<4} avg={row['avg_ms']} ms tracebacks={row['traceback_lines']}")
            for b in level_result["broken_connections"]:
                log(f"  BROKEN: {b}")
            for c in bench_conns:
                c.close()
            bench_conns = []
            time.sleep(1.0)
        exit_code = int(any(level["broken_connections"] for level in results))
    except Exception as exc:  # noqa: BLE001 - report and keep the run record
        record["error"] = f"{type(exc).__name__}: {exc}"
        log(f"ERROR {record['error']}")
        exit_code = 1
    except BaseException as exc:
        record["error"] = f"{type(exc).__name__}: {exc}"
        raise
    finally:
        for c in bench_conns:
            c.close()
        try:
            if server is not None:
                server.stop()
        except Exception as exc:
            record["cleanup_error"] = f"{type(exc).__name__}: {exc}"
            log(f"CLEANUP ERROR {record['cleanup_error']}")
            exit_code = 1
        if collect_outcomes and samples_by_level and not record.get("cleanup_error"):
            try:
                (run_dir / "command-task-samples.json").write_text(
                    json.dumps([{"players": level["players"], "samples": [
                        {"task_id": task, ("command_id" if direct else "ack_task_id"): marker, "latency_s": latency}
                        for task, marker, latency in samples]}
                        for level, samples in zip(record["results"], samples_by_level, strict=True)]),
                    encoding="utf-8")
                samples = [sample for level in samples_by_level for sample in level]
                if args.engine == "toast":
                    markers = {marker: task for task, marker, _ in samples if marker and task}
                    if len(markers) != sum(bool(marker and task) for task, marker, _ in samples):
                        raise ValueError("reused Toast outcome marker task ID")
                    outcomes = toast_outcomes(run_dir / "toast-outcomes.txt", markers)
                    key = 1
                elif direct:
                    outcomes = native_outcomes
                    key = 1
                else:
                    outcomes = barn_outcomes(run_dir / "logs" / "latest.jsonl",
                                             {task for task, _, _ in samples if task})
                    key = 0
                for level, samples in zip(record["results"], samples_by_level, strict=True):
                    summarize_commits(level, samples, outcomes, key)
                record["committed_goodput_valid"] = exit_code == 0 and all(
                    not level["unknown_outcomes"] and level["committed"] for level in record["results"])
                if direct and not record["committed_goodput_valid"]:
                    exit_code = 1
            except (OSError, ValueError, KeyError) as exc:
                record["outcome_error"] = f"{type(exc).__name__}: {exc}"
                if direct:
                    exit_code = 1
                log(f"OUTCOME ERROR {record['outcome_error']}")
        record["finished_utc"] = utc_stamp()
        (run_dir / "run.json").write_text(json.dumps(record, indent=2, default=str), encoding="utf-8")
        write_report(run_dir / "report.md", record)
        if not args.keep_db and exit_code == 0:
            for p in (db_copy, Path(str(db_copy) + ".new"), Path(str(db_copy) + ".new.PANIC")):
                try:
                    p.unlink()
                except FileNotFoundError:
                    pass
        log(f"wrote {run_dir / 'run.json'} and {run_dir / 'report.md'}")
    return exit_code


def write_report(path: Path, rec: dict) -> None:
    lines = [f"# bench_players: {rec['engine']} on Mongoose ({rec['started_utc']})", ""]
    fx = rec["fixture"]
    lines += [f"- fixture: `{fx['source_path']}` size={fx['size_bytes']} sha256=`{fx['sha256']}`",
              f"- engine: `{json.dumps(rec.get('server', {}), default=str)}`",
              f"- mix: " + ", ".join(f"{m['name']} {m['weight']}" for m in rec["mix"]) +
              f"; warmup {rec['warmup_s']}s, measure {rec['measure_s']}s, seeds 0x{rec['seed_base']:X}+idx",
              f"- repair applied: {rec.get('repair')} -> {rec.get('repair_result', {}).get('value')}",
              f"- roster: " + " ".join(f"#{e['obj']}" for e in rec.get("roster", [])), ""]
    if rec.get("error"):
        lines += [f"**ERROR:** {rec['error']}", ""]
    if rec.get("outcome_error"):
        lines += [f"**Outcome error:** {rec['outcome_error']}", ""]
    verdict = "Committed goodput is verified." if rec["committed_goodput_valid"] else "Committed goodput is unverified."
    timing = ("Terminal latency includes the socket bracket and observation of native command completion."
              if rec.get("measurement_completion") == "native" else
              "Terminal latencies include the probe round trip and polling scheduler delay.")
    lines += [f"{verdict} {timing} Forked background work is outside the measured input task.", ""]
    counts = ("native completions | failures" if rec.get("measurement_completion") == "native"
              else "terminal acknowledgements | transport failures")
    lines += [f"| players | terminal/s | {counts} | terminal p50 | terminal p99 | terminal p99.9 | terminal max | transport status |",
              "|---:|---:|---:|---:|---:|---:|---:|---:|:---|"]
    for r in rec.get("results", []):
        status = "invalid (broken connection)" if r.get("broken_connections") else "complete"
        lines.append(f"| {r['players']} | {r['completed_per_s']} | {r['completed']} | {r['failed']} | "
                     f"{r['p50_ms']} ms | {r['p99_ms']} ms | {r['p999_ms']} ms | {r['max_ms']} ms | {status} |")
    if any("committed" in r for r in rec.get("results", [])):
        lines += ["", "| players | committed/s | committed | aborted | unknown | committed p50 (ms) | committed p99 (ms) |",
                  "|---:|---:|---:|---:|---:|---:|---:|"]
        for r in rec["results"]:
            lines.append(f"| {r['players']} | {r['committed_per_s']} | {r['committed']} | {r['aborted']} | "
                         f"{r['unknown_outcomes']} | {r['committed_p50_ms']} | {r['committed_p99_ms']} |")
    for r in rec.get("results", []):
        lines += ["", f"Per shape at {r['players']} players:", "",
                  f"| shape | {counts} | terminal avg | traceback lines |", "|---|---:|---:|---:|---:|"]
        for s in r["shapes"]:
            lines.append(f"| {s['shape']} | {s['ok']} | {s['fail']} | {s['avg_ms']} ms | {s['traceback_lines']} |")
        if r.get("broken_connections"):
            lines += ["", "Broken connections: " + "; ".join(r["broken_connections"])]
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


if __name__ == "__main__":
    sys.exit(main())

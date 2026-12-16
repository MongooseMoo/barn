"""Attach the benchmark's native observer to its own pinned Toast child."""

import hashlib
import os
from pathlib import Path
import sys


def main():
    observer, pid, executable, database = sys.argv[1:]
    proc = Path("/proc") / str(int(pid))
    executable = Path(executable).resolve()
    if proc.joinpath("exe").resolve(strict=True) != executable:
        raise ValueError("recorded Toast PID is running a different executable")
    if os.fsencode(database) not in proc.joinpath("cmdline").read_bytes().split(b"\0"):
        raise ValueError("recorded Toast PID is not using the disposable database")
    with executable.open("rb") as binary:
        digest = hashlib.file_digest(binary, "sha256").hexdigest()
    # run_interpreter file offset and current_task_id relative to the PIE base.
    offsets = {
        "a748a93644fe2b973cc85dfed902454a0a56c8b368afdc8104161ec76154d098": (0x5D3B0, 0xDD988),
        "bbe362289b90186cfe201846f637f3ebe5662518db37bbeac7097b4a9def1f1f": (0x73050, 0x1197E8),
    }
    if digest not in offsets:
        raise ValueError("Toast executable differs from the binary qualified for native observation")
    interpreter, current_task = offsets[digest]
    mappings = proc.joinpath("maps").read_text().splitlines()
    base = next(int(row.split("-")[0], 16) for row in mappings
                if row.split(maxsplit=5)[-1] == str(executable) and row.split()[2] == "00000000")
    os.execv(observer, [observer, observer + ".bpf.o", str(executable), pid,
                       hex(interpreter), str(base + current_task)])


if __name__ == "__main__":
    main()

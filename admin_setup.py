"""Run as the backend owner, before pairing. Creates private operator configuration."""

import argparse
import os
import secrets
import stat
import subprocess
from pathlib import Path


def initialize(root):
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    if os.name == "nt":
        # icacls accepts numeric SIDs even on localized editions of Windows.
        import csv

        identity = subprocess.check_output(
            ["whoami", "/user", "/fo", "csv", "/nh"], text=True
        )
        sid = next(csv.reader([identity.strip()]))[1]
        subprocess.run(
            [
                "icacls",
                str(root),
                "/inheritance:r",
                "/grant:r",
                f"*{sid}:(OI)(CI)F",
                "*S-1-5-18:(OI)(CI)F",
            ],
            check=True,
            stdout=subprocess.DEVNULL,
        )
    else:
        root.chmod(0o700)
    (root / "policy").mkdir(mode=0o700, exist_ok=True)
    files = {
        root / "bridge.token": secrets.token_urlsafe(48),
        root / "read.token": secrets.token_urlsafe(48),
        root / "panel.token": secrets.token_urlsafe(48),
        root / "policy" / "allowlist.json": "{}\n",
    }
    for path, value in files.items():
        try:
            fd = os.open(
                path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, stat.S_IRUSR | stat.S_IWUSR
            )
        except FileExistsError:
            continue
        with os.fdopen(fd, "w", encoding="utf-8") as out:
            out.write(value)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    default = (
        Path(os.getenv("LOCALAPPDATA", Path.home() / ".config"))
        / "WhatsAppDotMonitorOwner"
    )
    p.add_argument("--directory", type=Path, default=default)
    root = p.parse_args().directory.resolve()
    initialize(root)
    print(f"WDM_CONFIG={root}")

"""Create/import the private offline version of the owner's conversation picker."""

import argparse
from collections import Counter
from contextlib import contextmanager
import fcntl
from hashlib import sha256
import hmac
import json
import os
from pathlib import Path
import re
import secrets
import subprocess

from .control import replace_json
from .db import JID, policy


MAX_SELECTION = 2 * 1024 * 1024
MARKER = '<script type="application/json" id="setup-data">null</script>'


@contextmanager
def setup_lock(root):
    with (root / "policy" / ".setup.lock").open("a") as handle:
        fcntl.flock(handle, fcntl.LOCK_EX)
        yield


def format_panel(payload):
    html = Path(__file__).with_name("panel.html").read_text("utf-8")
    # The labels are untrusted. Inert JSON cannot contain an HTML closing tag.
    data = json.dumps(payload, ensure_ascii=True).replace("<", r"\u003c")
    if html.count(MARKER) != 1:
        raise ValueError("Invalid panel template.")
    return html.replace(MARKER, MARKER.replace(">null<", ">" + data + "<")).replace(
        "connect-src 'self'", "connect-src 'none'"
    )


def display_labels(entries):
    labels = {}
    for key, (jid, label) in entries.items():
        name = label.strip()
        last4 = jid.split("@", 1)[0][-4:]
        if not name or JID.fullmatch(name) or re.fullmatch(r"[+()0-9 -]{4,}", name):
            name = f"Sem nome (final {last4})"
        labels[key] = name
    duplicates = Counter(labels.values())
    return {
        key: label if duplicates[label] == 1 else f"{label} ({int(key[1:]) + 1})"
        for key, label in labels.items()
    }


def policy_checksum(allowlist):
    return sha256(allowlist.read_bytes()).hexdigest()


def export_panel(root, destination, allowlist):
    with setup_lock(root):
        already = policy()
        process = subprocess.run(
            [str(root / "app" / "bridge"), "directory"],
            check=True, capture_output=True, timeout=55,
        )
        directory = {
            jid: name.strip() or "(sem nome)"
            for jid, name in json.loads(process.stdout).items()
            if JID.fullmatch(jid) and isinstance(name, str)
        }
        # Use opaque labels in exchanged files, with no raw JIDs or session secrets.
        directory.update(already)
        entries = {
            ("g" if jid.endswith("@g.us") else "c") + str(i): [jid, label]
            for i, (jid, label) in enumerate(sorted(directory.items()))
        }
        request = secrets.token_hex(16)
        settings = root / "sync-settings.json"
        payload = {
            "request": request,
            "directory": display_labels(entries),
            "selected": [k for k, row in entries.items() if row[0] in already],
            "configured": settings.exists() or bool(already),
        }
        result = format_panel(payload)
        with destination.open("x", encoding="utf-8") as out:
            out.write(result)
        replace_json(root / "policy" / "setup-pending.json", {
            "request": request,
            "entries": entries,
            "policy": policy_checksum(allowlist),
            "configured": settings.exists(),
        })


def apply_selection(root, source, allowlist):
    with setup_lock(root):
        with source.open("rb") as inp:
            raw = inp.read(MAX_SELECTION + 1)
        if len(raw) > MAX_SELECTION:
            raise ValueError("Selection file is too large.")
        submitted = json.loads(raw)
        pending_path = root / "policy" / "setup-pending.json"
        if not pending_path.exists():
            raise ValueError("There is no open panel selection.")
        pending = json.loads(pending_path.read_text("utf-8"))
        if not isinstance(submitted, dict):
            raise ValueError("Invalid panel selection.")
        key = submitted.get("request")
        selected = submitted.get("selected")
        entries = pending["entries"]
        if (
            not isinstance(key, str)
            or not hmac.compare_digest(key.encode(), pending["request"].encode())
            or not isinstance(selected, list)
            or any(not isinstance(k, str) or k not in entries for k in selected)
        ):
            raise ValueError("Invalid or expired selection. Generate a new panel.")
        settings = root / "sync-settings.json"
        if settings.exists() != pending["configured"] or (
            policy_checksum(allowlist) != pending["policy"]
        ):
            raise ValueError("The policy changed after this panel was opened. Generate a new panel.")
        approved = dict(entries[k] for k in selected)
        replace_json(allowlist, approved)
        if not settings.exists():
            replace_json(settings, False)
        pending_path.unlink()
        return len(approved)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("action", choices=("export", "apply"))
    p.add_argument("file", type=Path)
    args = p.parse_args()
    root = Path(os.environ["WDM_ON_DEMAND_ROOT"])
    allowlist = Path(os.environ["ALLOWLIST"])
    os.umask(0o077)
    try:
        if args.action == "export":
            export_panel(root, args.file, allowlist)
            print("Painel criado. O arquivo contém nomes: entregue somente ao titular.")
        else:
            count = apply_selection(root, args.file, allowlist)
            print(f"Seleção confirmada: {count} conversa(s). Nenhuma sincronização foi iniciada.")
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        if isinstance(exc, ValueError) and not isinstance(exc, (UnicodeError, json.JSONDecodeError)):
            p.exit(2, f"{exc}\n")
        p.exit(2, "Não foi possível ler ou atualizar a seleção. Confira o arquivo e o vínculo.\n")


if __name__ == "__main__":
    main()

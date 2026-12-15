import json
import os
import re
import sqlite3
from pathlib import Path

JID = re.compile(r"[0-9]+(?:-[0-9]+)?@(?:s\.whatsapp\.net|lid|g\.us)")
STATE = "/index/transcriptions.db"


def policy():
    data = json.loads(
        Path(os.getenv("ALLOWLIST", "/config/allowlist.json")).read_text("utf-8-sig")
    )
    if not isinstance(data, dict) or any(
        not JID.fullmatch(k) or not isinstance(v, str) or not v for k, v in data.items()
    ):
        raise ValueError("invalid allowlist")
    return data


def database(path=None, *, readonly=False):
    path = Path(path or os.getenv("INDEX_DB", STATE)).resolve()
    mode = "ro" if readonly else "rwc"
    db = sqlite3.connect(f"{path.as_uri()}?mode={mode}", uri=True, timeout=10)
    db.row_factory = sqlite3.Row
    db.execute("PRAGMA foreign_keys=ON")
    if readonly:
        db.execute("PRAGMA query_only=ON")
    return db


def initialize(db):
    db.execute("PRAGMA journal_mode=WAL")
    db.executescript(Path(__file__).with_name("index.sql").read_text("utf-8"))


def secret(path):
    token = Path(path).read_text("ascii").strip()
    if len(token) < 32:
        raise ValueError("invalid credential")
    return token

"""Opt-in MCP send preparation. Only an interactive local owner may dispatch."""
import argparse
import base64
import binascii
import hashlib
import json
import os
import re
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
from contextlib import closing
from pathlib import Path

MAX_ATTACHMENT = 8 * 1024 * 1024
TTL = 15 * 60
MAX_PENDING = 8
ID = re.compile(r"[0-9a-f]{32}")
PHONE = re.compile(r"[1-9][0-9]{6,14}")
NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._ -]{0,119}")


def private_directory(path):
    p = Path(path)
    if os.name != "posix" or not p.is_absolute() or p.resolve() != p:
        raise ValueError("absolute owner-only POSIX directory required")
    s = p.stat()
    if not stat.S_ISDIR(s.st_mode) or s.st_uid != os.getuid() or s.st_mode & 0o077:
        raise ValueError("owner-only directory required")
    return p


def digest(data):
    return hashlib.sha256(data).hexdigest()


def canonical(payload):
    return json.dumps(payload, sort_keys=True, ensure_ascii=True,
                      separators=(",", ":")).encode("ascii")


class SendStore:
    def __init__(self, root):
        self.root = private_directory(root)
        self.path = self.root / "mcp-send.sqlite"
        try:
            fd = os.open(self.path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
        except FileExistsError:
            pass
        else:
            os.close(fd)
        s = self.path.lstat()
        if (not stat.S_ISREG(s.st_mode) or s.st_nlink != 1 or
                s.st_uid != os.getuid() or s.st_mode & 0o077):
            raise ValueError("owner-only send database required")
        with closing(self.connect()) as db, db:
            db.execute("""CREATE TABLE IF NOT EXISTS drafts (
                id TEXT PRIMARY KEY, hash TEXT NOT NULL, expiry INTEGER NOT NULL,
                status TEXT NOT NULL, payload BLOB, attachment BLOB)""")

    def connect(self):
        db = sqlite3.connect(self.path, timeout=10)
        db.row_factory = sqlite3.Row
        db.execute("PRAGMA secure_delete=ON")
        return db

    @staticmethod
    def validate_id(request_id):
        if not isinstance(request_id, str) or not ID.fullmatch(request_id):
            raise ValueError("request_id must be 32 lowercase hexadecimal characters")

    @staticmethod
    def expire(db, now):
        db.execute("UPDATE drafts SET status='expired', payload=NULL, attachment=NULL "
                   "WHERE status='pending_owner_approval' AND expiry<=?", (now,))

    @staticmethod
    def summary(row):
        if row is None:
            raise ValueError("unknown request")
        return {"request_id": row["id"], "status": row["status"],
                "expires_at": row["expiry"], "sha256": row["hash"]}

    def prepare(self, request_id, phone, text, attachment_name=None,
                attachment_base64=None, attachment_mode=None):
        self.validate_id(request_id)
        if not isinstance(phone, str) or not PHONE.fullmatch(phone):
            raise ValueError("invalid international phone")
        if not isinstance(text, str) or len(text.encode("utf-8")) > 4096 or "\x00" in text:
            raise ValueError("text exceeds limit")
        attachment = None
        descriptor = None
        fields = (attachment_name, attachment_base64, attachment_mode)
        if any(x is not None for x in fields):
            if (not isinstance(attachment_name, str) or not NAME.fullmatch(attachment_name)
                    or attachment_name.endswith((".", " ")) or
                    attachment_mode not in ("photo", "document") or
                    not isinstance(attachment_base64, str) or
                    len(attachment_base64) > ((MAX_ATTACHMENT + 2) // 3) * 4):
                raise ValueError("invalid attachment metadata or size")
            try:
                attachment = base64.b64decode(attachment_base64, validate=True)
            except (ValueError, binascii.Error):
                raise ValueError("invalid base64") from None
            if not 0 < len(attachment) <= MAX_ATTACHMENT:
                raise ValueError("invalid attachment size")
            if attachment_mode == "photo" and not (
                attachment.startswith(b"\xff\xd8\xff") or
                attachment.startswith(b"\x89PNG\r\n\x1a\n") or
                (attachment[:4] == b"RIFF" and attachment[8:12] == b"WEBP")
            ):
                raise ValueError("photo must be JPEG, PNG or WebP")
            descriptor = {"name": attachment_name, "mode": attachment_mode,
                          "sha256": digest(attachment)}
        elif not text.strip():
            raise ValueError("text or attachment required")
        payload = {"approval_id": "mcp_" + request_id, "phone": phone, "text": text}
        if descriptor:
            payload["attachment"] = descriptor
        encoded = canonical(payload)
        hashed = digest(encoded)
        now = int(time.time())
        with closing(self.connect()) as db, db:
            db.execute("BEGIN IMMEDIATE")
            self.expire(db, now)
            row = db.execute("SELECT * FROM drafts WHERE id=?", (request_id,)).fetchone()
            if row is not None:
                if row["hash"] != hashed:
                    raise ValueError("request ID already bound to another payload")
                return self.summary(row)
            if db.execute("SELECT count(*) FROM drafts WHERE status='pending_owner_approval'").fetchone()[0] >= MAX_PENDING:
                raise ValueError("pending queue full")
            if db.execute("SELECT count(*) FROM drafts").fetchone()[0] >= 10000:
                raise ValueError("request journal full")
            db.execute("INSERT INTO drafts VALUES(?,?,?,'pending_owner_approval',?,?)",
                       (request_id, hashed, now + TTL, encoded, attachment))
            return self.summary(db.execute("SELECT * FROM drafts WHERE id=?", (request_id,)).fetchone())

    def status(self, request_id):
        self.validate_id(request_id)
        with closing(self.connect()) as db, db:
            db.execute("BEGIN IMMEDIATE")
            self.expire(db, int(time.time()))
            return self.summary(db.execute("SELECT * FROM drafts WHERE id=?", (request_id,)).fetchone())

    def owner_payload(self, request_id):
        self.validate_id(request_id)
        with closing(self.connect()) as db, db:
            db.execute("BEGIN IMMEDIATE")
            self.expire(db, int(time.time()))
            row = db.execute("SELECT * FROM drafts WHERE id=?", (request_id,)).fetchone()
            if row is None or row["status"] != "pending_owner_approval":
                raise ValueError("draft unavailable")
            if digest(row["payload"]) != row["hash"]:
                raise ValueError("draft integrity check failed")
            payload = json.loads(row["payload"])
            attachment = row["attachment"]
            if ("attachment" in payload) != (attachment is not None) or (
                attachment is not None and digest(attachment) != payload["attachment"]["sha256"]
            ):
                raise ValueError("attachment integrity check failed")
            return payload, attachment, self.summary(row)

    def _claim(self, request_id, hashed):
        with closing(self.connect()) as db, db:
            db.execute("BEGIN IMMEDIATE")
            self.expire(db, int(time.time()))
            result = db.execute("UPDATE drafts SET status='attempt_unknown',payload=NULL,attachment=NULL "
                                "WHERE id=? AND hash=? AND status='pending_owner_approval'",
                                (request_id, hashed))
            if result.rowcount != 1:
                raise ValueError("draft expired, changed or already attempted")

    def _accepted(self, request_id):
        with closing(self.connect()) as db, db:
            db.execute("UPDATE drafts SET status='accepted_by_whatsapp' "
                       "WHERE id=? AND status='attempt_unknown'", (request_id,))


def owner_send(store, request_id, state, transport, *, confirm=input, output=print):
    """Local operator only; never exposed as MCP handler."""
    payload, attachment, info = store.owner_payload(request_id)
    state = private_directory(state)
    output("Review exact JSON (escaped characters are part of JSON):")
    output(json.dumps(payload, ensure_ascii=True, indent=2))
    output("Request digest: " + info["sha256"])
    with tempfile.TemporaryDirectory(dir=store.root, prefix="review-") as review:
        if attachment is not None:
            preview = Path(review) / payload["attachment"]["name"]
            preview.write_bytes(attachment)
            preview.chmod(0o600)
            output("Inspect the exact private attachment without executing it: " + str(preview))
        challenge = "SEND " + request_id + " " + info["sha256"]
        if confirm("To approve this exact draft once, type " + challenge + "\n") != challenge:
            raise ValueError("owner approval not given")
        staged = None
        try:
            if attachment is not None:
                directory = state / "outbound-staging"
                directory.mkdir(mode=0o700, exist_ok=True)
                private_directory(directory)
                staged = directory / payload["attachment"]["name"]
                fd = os.open(staged, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
                with os.fdopen(fd, "wb") as out:
                    out.write(attachment)
            store._claim(request_id, info["sha256"])
            result = transport(canonical(payload))
            if isinstance(result, dict) and result.get("status") == "accepted_by_whatsapp":
                store._accepted(request_id)
            return store.status(request_id)
        finally:
            if staged is not None and 'fd' in locals():
                staged.unlink(missing_ok=True)


def main():
    parser = argparse.ArgumentParser(description="Local owner review and one-shot send")
    parser.add_argument("command", choices=["approve"])
    parser.add_argument("request_id")
    args = parser.parse_args()
    if not (sys.stdin.isatty() and sys.stdout.isatty()):
        parser.error("owner must review and confirm in a local interactive terminal")
    if os.environ.get("MCP_ALLOW_SEND") != "1":
        parser.error("MCP send is disabled")
    try:
        store = SendStore(os.environ["MCP_SEND_DIR"])
        state = os.environ["WDM_STATE"]
        script = Path(__file__).resolve().parents[1] / "cloud" / "run.sh"

        def transport(encoded):
            proc = subprocess.run(["bash", str(script), "send-approved"], input=encoded,
                                  capture_output=True, timeout=240, check=False)
            if proc.returncode != 0:
                return {}
            return json.loads(proc.stdout)

        print(json.dumps(owner_send(store, args.request_id, state, transport)))
    except (OSError, ValueError, KeyError, subprocess.SubprocessError):
        parser.exit(1, "No confirmed result. Check the request status; do not retry an uncertain send.\n")


if __name__ == "__main__":
    main()


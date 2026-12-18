import argparse
import json
import logging
import os
import threading
import time
import uuid
from contextlib import closing
from datetime import datetime, timezone
from http.client import HTTPConnection
from io import BytesIO
from urllib.parse import urlsplit

from .db import database, initialize, policy, secret

LOG = logging.getLogger("monitor")
LIMIT = 64 << 20
MAX_ATTEMPTS = 6


def utc(value):
    parsed = datetime.fromisoformat(str(value).replace("Z", "+00:00"))
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return parsed.astimezone(timezone.utc).isoformat(timespec="microseconds")


def sync(db, source, allowed):
    """Commit each source batch and its per-chat cursor in one index transaction."""
    count = 0
    with db:
        db.execute("BEGIN IMMEDIATE")
        revoked = {
            r[0] for r in db.execute("SELECT chat FROM cursors")
        } - allowed.keys()
        for chat in revoked:
            for table in ("docs", "outbox", "cursors", "index_errors"):
                db.execute(f"DELETE FROM {table} WHERE chat=?", (chat,))
    # One indexed query identifies chats with work instead of opening a
    # transaction for every address-book entry on each polling cycle.
    cursor_map = dict(db.execute("SELECT chat,seq FROM cursors"))
    todo = source.execute(
        """SELECT a.key FROM json_each(?) AS a
        WHERE EXISTS (SELECT 1 FROM dot_changes c WHERE c.chat_jid=a.key AND c.seq>a.value)""",
        (json.dumps({chat: cursor_map.get(chat, 0) for chat in allowed}),),
    ).fetchall()
    for (chat,) in todo:
        with db:
            db.execute("BEGIN IMMEDIATE")
            last = db.execute(
                "SELECT seq FROM cursors WHERE chat=?", (chat,)
            ).fetchone()
            rows = source.execute(
                """
                SELECT c.seq,c.id,m.id AS found,m.sender,m.timestamp,m.is_from_me,m.media_type,m.content
                FROM dot_changes c LEFT JOIN messages m ON (m.chat_jid,m.id)=(c.chat_jid,c.id)
                WHERE c.chat_jid=? AND c.seq>? ORDER BY c.seq LIMIT 250""",
                (chat, last[0] if last else 0),
            )
            for r in rows:
                db.execute(
                    "INSERT OR REPLACE INTO cursors VALUES(?,?)", (chat, r["seq"])
                )
                count += 1
                db.execute(
                    "DELETE FROM index_errors WHERE chat=? AND id=?", (chat, r["id"])
                )
                if r["found"] is None:
                    db.execute(
                        "DELETE FROM docs WHERE chat=? AND id=?", (chat, r["id"])
                    )
                else:
                    try:
                        timestamp = utc(r["timestamp"])
                    except (ValueError, OverflowError):
                        db.execute(
                            "DELETE FROM docs WHERE chat=? AND id=?", (chat, r["id"])
                        )
                        db.execute(
                            "INSERT INTO index_errors VALUES(?,?,'timestamp')",
                            (chat, r["id"]),
                        )
                        continue
                    db.execute(
                        """
                        INSERT INTO docs(chat,id,sender,timestamp,from_me,media,text)
                        VALUES(?,?,?,?,?,?,?) ON CONFLICT(chat,id) DO UPDATE SET
                        sender=excluded.sender,timestamp=excluded.timestamp,from_me=excluded.from_me,
                        media=excluded.media,text=excluded.text
                        WHERE (sender,timestamp,from_me,media,text) IS NOT
                              (excluded.sender,excluded.timestamp,excluded.from_me,excluded.media,excluded.text)
                        """,
                        (
                            chat,
                            r["id"],
                            r["sender"],
                            timestamp,
                            int(bool(r["is_from_me"])),
                            r["media_type"] or "",
                            r["content"] or "",
                        ),
                    )
                    if r["media_type"] == "audio":
                        db.execute(
                            """INSERT OR IGNORE INTO jobs(doc)
                            SELECT row FROM docs WHERE chat=? AND id=?""",
                            (chat, r["id"]),
                        )
    return count


def bridge(route, payload=None):
    token = secret(os.getenv("BRIDGE_TOKEN_FILE", "/secrets/bridge"))
    base = urlsplit(os.getenv("BRIDGE_URL", "http://127.0.0.1:8091"))
    if base.scheme != "http" or not base.hostname or base.username or base.path:
        raise ValueError("invalid internal bridge URL")
    with closing(
        HTTPConnection(base.hostname, base.port, timeout=100 if payload else 3)
    ) as conn:
        conn.request(
            "POST" if payload else "GET",
            route,
            body=json.dumps(payload).encode() if payload else None,
            headers={
                "Authorization": "Bearer " + token,
                "Content-Type": "application/json",
            },
        )
        r = conn.getresponse()
        if r.status != 200:
            raise OSError(f"bridge HTTP {r.status}")
        data = r.read(LIMIT + 1 if payload else 1024)
    if len(data) > LIMIT:
        raise ValueError("media too large")
    return data


class AudioConfigurationError(RuntimeError):
    """The selected Python cannot run the local audio engine."""


def whisper_model_class():
    try:
        from faster_whisper import WhisperModel
    except (ImportError, OSError) as exc:
        raise AudioConfigurationError(
            "Cannot load faster-whisper in the selected Python. "
            "Use the plugin's virtual environment without resolving its Python symlink, "
            "and install or repair the audio requirements there."
        ) from exc
    return WhisperModel


class Transcriber:
    def __init__(self):
        self.engine = None
        self.model = os.getenv("WHISPER_MODEL", "small")

    def check_configuration(self):
        if self.engine is None:
            whisper_model_class()

    def __call__(self, data):
        if self.engine is None:
            self.engine = whisper_model_class()(
                self.model,
                device=os.getenv("WHISPER_DEVICE", "cpu"),
                compute_type=os.getenv("WHISPER_COMPUTE", "int8"),
                cpu_threads=int(os.getenv("WHISPER_CPU_THREADS", "2")),
            )
        segments, info = self.engine.transcribe(
            BytesIO(data),
            vad_filter=True,
            language=os.getenv("WHISPER_LANGUAGE") or None,
        )
        return (
            " ".join(s.text.strip() for s in segments).strip(),
            info.language,
            self.model,
        )


def process_one(db, download, transcribe, now=time.time):
    allowed = policy()
    selective = os.getenv("WDM_BOUNDED_CYCLE") == "1"
    join = "JOIN audio_requests a ON a.doc=j.doc" if selective else ""
    order = "a.requested_at,j.doc" if selective else "j.available,j.doc"
    lease = uuid.uuid4().hex
    with db:
        db.execute("BEGIN IMMEDIATE")
        row = db.execute(
            f"""SELECT d.chat,d.id,j.doc,j.attempts FROM jobs j JOIN docs d ON d.row=j.doc {join}
            WHERE j.status IN ('pending','running','retry') AND j.available<=?
            AND d.chat IN (SELECT value FROM json_each(?)) ORDER BY {order} LIMIT 1""",
            (now(), json.dumps(list(allowed))),
        ).fetchone()
        if not row:
            return False
        db.execute(
            "UPDATE jobs SET status='running',lease=?,available=? WHERE doc=?",
            (lease, now() + 1800, row["doc"]),
        )
    try:
        if isinstance(transcribe, Transcriber):
            transcribe.check_configuration()
        data = download(row["chat"], row["id"])
        text, language, model = transcribe(data)
        with db:
            if row["chat"] not in policy():
                db.execute(
                    "UPDATE jobs SET status='pending',available=0,lease=NULL WHERE doc=? AND lease=?",
                    (row["doc"], lease),
                )
                return True
            claimed = db.execute(
                """UPDATE jobs SET status='done',lease=NULL,error=NULL
                WHERE doc=? AND lease=?""",
                (row["doc"], lease),
            ).rowcount
            if claimed:
                db.execute(
                    "UPDATE docs SET transcript=?,language=?,model=? WHERE row=?",
                    (text, language, model, row["doc"]),
                )
    except Exception as exc:
        attempts = row["attempts"] + 1
        configuration_failed = isinstance(exc, AudioConfigurationError)
        status = "failed" if configuration_failed or attempts >= MAX_ATTEMPTS else "retry"
        with db:
            db.execute(
                """UPDATE jobs SET status=?,attempts=?,available=?,error=?,lease=NULL
                WHERE doc=? AND lease=?""",
                (
                    status,
                    attempts,
                    0 if configuration_failed else now() + min(3600, 15 * 2**attempts),
                    type(exc).__name__,
                    row["doc"],
                    lease,
                ),
            )
        if configuration_failed:
            LOG.warning("Audio configuration: %s", exc)
        else:
            LOG.warning("audio job %s (%s)", status, type(exc).__name__)
    return True


def audio_loop():
    engine = Transcriber()
    with closing(database()) as db:
        while True:
            try:
                if json.loads(bridge("/health"))["connected"] and process_one(
                    db,
                    lambda chat, mid: bridge("/audio", {"chat": chat, "id": mid}),
                    engine,
                ):
                    continue
            except Exception as exc:
                LOG.warning("audio worker waiting (%s)", type(exc).__name__)
            time.sleep(5)


def run():
    logging.basicConfig(level=logging.INFO)
    if os.getenv("WDM_BOUNDED_CYCLE") == "1":
        # Bound resource use even if the gateway is forcibly stopped.
        watchdog = threading.Timer(190, os._exit, args=(1,))
        watchdog.daemon = True
        watchdog.start()
    with closing(database()) as db:
        initialize(db)
        parser = argparse.ArgumentParser()
        parser.add_argument("--retry-failed", action="store_true")
        if parser.parse_args().retry_failed:
            with db:
                db.execute(
                    "UPDATE jobs SET status='pending',attempts=0,available=0,error=NULL WHERE status='failed'"
                )
            return
        threading.Thread(target=audio_loop, daemon=True).start()
        while True:
            count = 0
            try:
                connected = json.loads(bridge("/health"))["connected"]
            except Exception:
                connected = False
            try:
                with closing(
                    database(
                        os.getenv("MESSAGES_DB", "/source/messages.db"), readonly=True
                    )
                ) as src:
                    count = sync(db, src, policy())
                    last = src.execute(
                        "SELECT value FROM dot_meta WHERE key='last_sync'"
                    ).fetchone()
                status = "ok"
            except Exception as exc:
                last = None
                status = "waiting"
                LOG.warning("source unavailable (%s)", type(exc).__name__)
            with db:
                values = {
                    "connected": str(int(connected)),
                    "heartbeat": str(time.time()),
                    "index": status,
                    "index_idle": str(int(count == 0)),
                }
                if last:
                    values["last_sync"] = last[0]
                db.executemany(
                    "INSERT OR REPLACE INTO health VALUES(?,?)", values.items()
                )
            if count:
                LOG.info("indexed %d source changes", count)
            time.sleep(0.1 if count >= 250 else 3)


if __name__ == "__main__":
    run()

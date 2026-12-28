"""Run bounded synchronization sessions from the local gateway."""

import json
import os
import re
import sqlite3
import subprocess
import sys
import threading
import time
from contextlib import closing
from pathlib import Path
from datetime import datetime, timezone

from .db import JID, database, initialize, policy, secret
from .worker import AudioConfigurationError, bridge, sync, whisper_model_class


def sync_diagnostics(health, targeted):
    """Reject incomplete diagnostics (e.g. an older installed bridge)."""
    backfill = health.get("backfill")
    status = backfill.get("status") if isinstance(backfill, dict) else None
    records = backfill.get("received_records") if isinstance(backfill, dict) else None
    observed = backfill.get("observed_records", records) if isinstance(backfill, dict) else None
    unresolved = health.get("unresolved_decryptions")
    errors = health.get("processing_errors")
    valid_counts = (
        all(type(x) is int and x >= 0 for x in (unresolved, errors, records, observed))
        and records <= observed <= 50
        and (status != "response_received" or records > 0)
    )
    valid_status = status in {
        "not_requested", "pending", "waiting", "response_received",
        "empty_response", "no_anchor", "no_response", "unconfirmed_response", "partial_response",
        "request_failed", "unavailable",
    }
    available = valid_counts and valid_status and (targeted == (status != "not_requested"))
    build = health.get("build")
    provenance = {}
    if isinstance(build, dict):
        protocol = build.get("history_protocol")
        if type(protocol) is int and protocol > 0:
            provenance["history_protocol"] = protocol
        revision = build.get("revision")
        if isinstance(revision, str) and re.fullmatch("[0-9a-f]{40,64}", revision):
            provenance["revision"] = revision
        if type(build.get("modified")) is bool:
            provenance["modified"] = build["modified"]
    if not available:
        return {
            "unresolved_decryptions": None, "processing_errors": None,
            "backfill": {"status": "unsupported" if targeted else "not_requested",
                         "received_records": None, "observed_records": None},
            "diagnostics_available": False, "bridge_build": provenance,
        }
    return {
        "unresolved_decryptions": unresolved, "processing_errors": errors,
        "backfill": {"status": status, "received_records": records, "observed_records": observed},
        "diagnostics_available": True, "bridge_build": provenance,
    }


def is_partial(diagnostics):
    return (
        not diagnostics["diagnostics_available"]
        or bool(diagnostics["unresolved_decryptions"])
        or bool(diagnostics["processing_errors"])
        or bool(diagnostics.get("unindexed_records"))
        or diagnostics["backfill"]["status"] not in ("not_requested", "response_received")
    )


def replace_json(path, data):
    staging = path.with_suffix(".tmp")
    staging.write_text(json.dumps(data, ensure_ascii=False, indent=2), "utf-8")
    staging.replace(path)


class Controller:
    def __init__(self, root):
        self.root = Path(root)
        self.bridge_executable = self.root / "app" / (
            "bridge.exe" if os.name == "nt" else "bridge"
        )
        self.settings = self.root / "sync-settings.json"
        self.last_cycle = self.root / "last-cycle.json"
        self.lock = threading.RLock()
        self.admin = secret(self.root / "panel.token")
        self.catalog = {}
        self.state = (
            json.loads(self.last_cycle.read_text("utf-8"))
            if self.last_cycle.exists()
            else {"status": "idle"}
        )
        self.stop = threading.Event()
        self.task = None
        self.backfill_chat = None
        self.backfill_anchor = None
        self.next_run = time.monotonic() + 3600
        with closing(database()) as db:
            initialize(db)
        threading.Thread(target=self.schedule, daemon=True).start()

    def hourly(self):
        return (
            self.settings.exists()
            and json.loads(self.settings.read_text("utf-8")) is True
        )

    def schedule(self):
        while not self.stop.wait(10):
            with self.lock:
                if self.hourly() and time.monotonic() >= self.next_run:
                    self.start()

    def start(self, args=None):
        if args is None:
            args = {}
        if not isinstance(args, dict) or set(args) - {"chat", "anchor_id"}:
            raise ValueError("invalid sync arguments")
        chat = args.get("chat")
        if "chat" in args and (
            not isinstance(chat, str) or not JID.fullmatch(chat) or chat not in policy()
        ):
            raise ValueError("history request unavailable")
        anchor = args.get("anchor_id")
        if "anchor_id" in args and (
            chat is None or not isinstance(anchor, str) or
            not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", anchor)
        ):
            raise ValueError("invalid anchor ID")
        with self.lock:
            if self.state["status"] == "running":
                if chat is not None and (chat != self.backfill_chat or anchor != self.backfill_anchor):
                    raise ValueError("another sync is already running; wait for it to finish")
                return dict(self.state)
            if not self.stop.is_set():
                self.backfill_chat = chat
                self.backfill_anchor = anchor
                self.state = {"status": "running", "started": time.time(), "coverage": "observed_delivery_only"}
                self.next_run = time.monotonic() + 3600
                self.task = threading.Thread(target=self.run, args=(chat, anchor), daemon=True)
                self.task.start()
            return dict(self.state)

    def close(self):
        self.stop.set()
        with self.lock:
            task = self.task
        if task:
            task.join()

    def audio(self, args, request=False):
        if (
            not isinstance(args, dict)
            or set(args) != {"chat", "id"}
            or any(
                not isinstance(value, str) or not 0 < len(value) <= 512
                for value in args.values()
            )
        ):
            raise ValueError("Informe chat e id do áudio.")
        chat, mid = args["chat"], args["id"]
        with self.lock:
            if chat not in policy():
                return {"status": "unavailable"}
            with closing(database()) as db, db:
                db.execute("BEGIN IMMEDIATE")
                row = db.execute(
                    """SELECT d.row,d.transcript,d.language,d.model,j.status,j.available,a.doc
                    FROM docs d LEFT JOIN jobs j ON j.doc=d.row LEFT JOIN audio_requests a ON a.doc=d.row
                    WHERE d.chat=? AND d.id=? AND d.media='audio'""",
                    (chat, mid),
                ).fetchone()
                if row is None:
                    return {"status": "unavailable"}
                if row["transcript"] is not None:
                    return {
                        "status": "done",
                        "transcript": row["transcript"],
                        "language": row["language"],
                        "model": row["model"],
                    }
                status = row["status"] if row["doc"] is not None else "not_requested"
                if request and status != "failed":
                    try:
                        whisper_model_class()
                    except AudioConfigurationError as exc:
                        return {
                            "status": "unavailable",
                            "reason": "audio_configuration",
                            "message": str(exc),
                        }
                    db.execute(
                        "INSERT OR IGNORE INTO jobs(doc) VALUES(?)", (row["row"],)
                    )
                    db.execute(
                        "INSERT OR IGNORE INTO audio_requests VALUES(?,?)",
                        (row["row"], time.time()),
                    )
                    status = row["status"] or "pending"
            if request and (
                status in ("pending", "running")
                or (status == "retry" and row["available"] <= time.time())
            ):
                self.start()
            return {
                "status": status,
                "cycle": self.state["status"],
                "retry_after": row["available"] if status == "retry" else None,
            }

    def run(self, backfill_chat=None, backfill_anchor=None):
        children = []
        result = "failed"
        targeted = backfill_chat is not None
        diagnostics = sync_diagnostics({}, targeted)
        try:
            allowed = policy()
            if not allowed:
                result = "empty_allowlist"
                return
            if targeted and backfill_chat not in allowed:
                diagnostics["backfill"]["status"] = "unavailable"
                result = "partial"
                return
            # A prior bridge understands --chat but ignores the anchor
            # environment variable. Fail closed before starting that binary.
            if backfill_anchor is not None:
                try:
                    version = subprocess.run(
                        [str(self.bridge_executable), "version"],
                        capture_output=True, timeout=5, check=True,
                    )
                    build = json.loads(version.stdout)
                    supported = type(build.get("history_protocol")) is int and build["history_protocol"] >= 2
                except (OSError, ValueError, AttributeError, subprocess.SubprocessError):
                    supported = False
                if not supported:
                    result = "partial"
                    diagnostics["backfill"]["status"] = "unsupported"
                    return
            with closing(database()) as db, db:
                db.execute(
                    "DELETE FROM health WHERE key IN ('heartbeat','index_idle','connected')"
                )
                db.execute(
                    "UPDATE jobs SET status='retry',lease=NULL,available=0 WHERE status='running'"
                )
            for name, cmd in (
                ("bridge", [str(self.bridge_executable), "serve"]),
                ("worker", [sys.executable, "-m", "monitor.worker"]),
            ):
                log = self.root / "logs" / f"batch-{name}.log"
                if log.exists() and log.stat().st_size > 5 * 1024 * 1024:
                    log.replace(log.with_suffix(".old"))
                env = {**os.environ, "WDM_BOUNDED_CYCLE": "1"}
                env.pop("WDM_BACKFILL_CHAT", None)
                env.pop("WDM_BACKFILL_ANCHOR", None)
                if targeted and name == "bridge":
                    env["WDM_BACKFILL_CHAT"] = backfill_chat
                    if backfill_anchor is not None:
                        env["WDM_BACKFILL_ANCHOR"] = backfill_anchor
                with log.open("ab") as stream:
                    children.append(
                        subprocess.Popen(
                            cmd,
                            stdout=stream,
                            stderr=stream,
                            env=env,
                        )
                    )
            deadline = time.monotonic() + 180
            stable = None
            with closing(database(readonly=True)) as db:
                while not self.stop.is_set() and time.monotonic() < deadline:
                    if any(p.poll() is not None for p in children):
                        return
                    try:
                        health = json.loads(bridge("/health"))
                    except (OSError, ValueError):
                        health = {}
                    indexed = dict(db.execute("SELECT key,value FROM health"))
                    active = db.execute(
                        """SELECT count(*) FROM jobs j JOIN audio_requests a ON a.doc=j.doc
                        JOIN docs d ON d.row=j.doc
                        WHERE (status IN ('pending','running') OR (status='retry' AND available<=?))
                        AND d.chat IN (SELECT value FROM json_each(?))""",
                        (time.time(), json.dumps(list(policy()))),
                    ).fetchone()[0]
                    ready = (
                        health.get("connected")
                        and health.get("offline_ready")
                        and indexed.get("index") == "ok"
                        and indexed.get("index_idle") == "1"
                        and time.time() - float(indexed.get("heartbeat", 0)) < 10
                    )
                    diagnostics = sync_diagnostics(health, targeted)
                    # Explicit history requests must wait for a response or
                    # terminal diagnostic; a quiet index alone is insufficient.
                    if ready and not active and diagnostics["backfill"]["status"] not in ("pending", "waiting"):
                        seq = db.execute("SELECT max(seq) FROM outbox").fetchone()[0]
                        fingerprint = (seq, diagnostics)
                        if stable is None or stable[0] != fingerprint:
                            stable = (fingerprint, time.monotonic())
                        elif time.monotonic() - stable[1] >= 15:
                            result = "partial" if is_partial(diagnostics) else "completed"
                            return
                    else:
                        stable = None
                    self.stop.wait(2)
            result = "interrupted" if self.stop.is_set() else "time_limit"
        finally:
            for process in reversed(children):
                if process.poll() is None:
                    process.terminate()
                    process.wait(timeout=10)
            if children:
                try:
                    with (
                        closing(database()) as db,
                        closing(
                            database(os.environ["MESSAGES_DB"], readonly=True)
                        ) as source,
                    ):
                        # Catch records committed after the worker's last polling pass,
                        # including late decrypt failures/recoveries before disconnect.
                        allowed = policy()
                        while sync(db, source, allowed):
                            pass
                        allowed_keys = json.dumps(list(allowed))
                        try:
                            diagnostics["unresolved_decryptions"] = source.execute(
                                """SELECT count(*) FROM dot_decrypt_gaps WHERE stamp>=?
                                AND chat_jid IN (SELECT value FROM json_each(?))""",
                                (int(time.time()) - 7 * 86400, allowed_keys),
                            ).fetchone()[0]
                        except sqlite3.OperationalError:
                            diagnostics["diagnostics_available"] = False
                        diagnostics["unindexed_records"] = db.execute(
                            "SELECT count(*) FROM index_errors WHERE chat IN (SELECT value FROM json_each(?))",
                            (allowed_keys,),
                        ).fetchone()[0]
                        if targeted and backfill_chat not in allowed:
                            diagnostics["backfill"]["status"] = "unavailable"
                        if result in ("completed", "partial"):
                            result = "partial" if is_partial(diagnostics) else "completed"
                        last = source.execute(
                            "SELECT value FROM dot_meta WHERE key='last_sync'"
                        ).fetchone()
                        with db:
                            db.execute(
                                "INSERT OR REPLACE INTO health VALUES('connected','0')"
                            )
                            db.execute(
                                "INSERT OR REPLACE INTO health VALUES('index','ok')"
                            )
                            db.execute(
                                "INSERT OR REPLACE INTO health VALUES('heartbeat',?)",
                                (str(time.time()),),
                            )
                            if last:
                                db.execute(
                                    "INSERT OR REPLACE INTO health VALUES('last_sync',?)",
                                    (last[0],),
                                )
                except (OSError, ValueError, KeyError, sqlite3.Error):
                    result = "failed"
            with self.lock:
                if diagnostics["backfill"]["status"] in ("pending", "waiting"):
                    diagnostics["backfill"]["status"] = (
                        "partial_response" if diagnostics["backfill"]["received_records"] else "no_response"
                    )
                self.state = {
                    **self.state, "status": result, "finished": time.time(),
                    "coverage": "observed_delivery_only", "diagnostics": diagnostics,
                }
                self.backfill_chat = None
                self.backfill_anchor = None
                replace_json(self.last_cycle, self.state)
                # Cycle timestamps are distinct from the latest message persistence
                # watermark. A quiet sync may complete without any new message.
                try:
                    stamp = datetime.fromtimestamp(self.state["finished"], timezone.utc).isoformat()
                    with closing(database()) as db, db:
                        db.executemany("INSERT OR REPLACE INTO health VALUES(?,?)", (
                            ("last_cycle_finished_utc", stamp),
                            ("last_cycle_status", result),
                        ))
                        if result == "completed":
                            db.execute("INSERT OR REPLACE INTO health VALUES('last_completed_cycle_utc',?)", (stamp,))
                except (OSError, sqlite3.Error):
                    # Diagnostic metadata must not hide the cycle state.
                    pass

    def panel(self, action, data):
        with self.lock:
            if action == "directory":
                if self.state["status"] == "running":
                    raise ValueError("Aguarde a sincronização em andamento.")
                response = subprocess.run(
                    [str(self.bridge_executable), "directory"],
                    capture_output=True,
                    timeout=55,
                    check=True,
                )
                self.catalog = {
                    k: v or k
                    for k, v in json.loads(response.stdout).items()
                    if JID.fullmatch(k)
                }
            if action == "save":
                selected = data.get("selected")
                hourly = data.get("hourly")
                choices = policy() | self.catalog
                if (
                    not isinstance(selected, list)
                    or type(hourly) is not bool
                    or any(not isinstance(j, str) or j not in choices for j in selected)
                ):
                    raise ValueError("Seleção inválida.")
                if hourly and not self.hourly():
                    self.next_run = time.monotonic() + 3600
                replace_json(
                    Path(os.environ["ALLOWLIST"]), {j: choices[j] for j in selected}
                )
                replace_json(self.settings, hourly)
            allowed = policy()
            return {
                "directory": allowed | self.catalog,
                "selected": list(allowed),
                "configured": self.settings.exists() or bool(allowed),
                "hourly": self.hourly(),
                "sync": self.state,
            }

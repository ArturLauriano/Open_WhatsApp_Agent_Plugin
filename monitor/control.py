"""Run bounded synchronization sessions from the local gateway."""

import json
import os
import sqlite3
import subprocess
import sys
import threading
import time
from contextlib import closing
from pathlib import Path

from .db import JID, database, initialize, policy, secret
from .worker import AudioConfigurationError, bridge, sync, whisper_model_class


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

    def start(self):
        with self.lock:
            if not self.stop.is_set() and self.state["status"] != "running":
                self.state = {"status": "running", "started": time.time()}
                self.next_run = time.monotonic() + 3600
                self.task = threading.Thread(target=self.run, daemon=True)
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

    def run(self):
        children = []
        result = "failed"
        try:
            if not policy():
                result = "empty_allowlist"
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
                with log.open("ab") as stream:
                    children.append(
                        subprocess.Popen(
                            cmd,
                            stdout=stream,
                            stderr=stream,
                            env={**os.environ, "WDM_BOUNDED_CYCLE": "1"},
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
                    if ready and not active:
                        seq = db.execute("SELECT max(seq) FROM outbox").fetchone()[0]
                        if stable is None or stable[0] != seq:
                            stable = (seq, time.monotonic())
                        elif time.monotonic() - stable[1] >= 15:
                            result = "completed"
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
                        # Catch records committed after the worker's last polling pass.
                        while sync(db, source, policy()):
                            pass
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
                self.state = {**self.state, "status": result, "finished": time.time()}
                replace_json(self.last_cycle, self.state)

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

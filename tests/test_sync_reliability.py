import io
import json
import os
import sqlite3
import shutil
import subprocess
import tempfile
import threading
import time
import unittest
from contextlib import closing, redirect_stdout
from pathlib import Path
from http.server import ThreadingHTTPServer
from urllib.request import Request
from unittest.mock import patch

import dot_monitor
from monitor.api import Handler
from monitor.control import Controller, is_partial, sync_diagnostics
from monitor.db import database


CHAT = "123@g.us"
OTHER = "456@g.us"


def health(status="not_requested", gaps=0, errors=0, received=0):
    return {
        "connected": True,
        "offline_ready": True,
        "unresolved_decryptions": gaps,
        "processing_errors": errors,
        "backfill": {"status": status, "received_records": received},
    }


class SyncReliabilityTests(unittest.TestCase):
    @unittest.skipUnless(os.name == "posix" and shutil.which("flock"), "requires POSIX flock")
    def test_directory_wrapper_waits_for_shared_connection_lock(self):
        import fcntl
        with tempfile.TemporaryDirectory() as temp:
            state = Path(temp)
            (state / "app").mkdir()
            bridge = state / "app" / "bridge"
            bridge.write_text('#!/bin/sh\nprintf started > "$WDM_STATE/bridge-started"\n')
            bridge.chmod(0o700)
            bin_dir = state / "bin"
            bin_dir.mkdir()
            flock = bin_dir / "flock"
            flock.write_text('#!/bin/sh\nprintf attempted > "$WDM_STATE/lock-attempted"\nexec "' + shutil.which("flock") + '" "$@"\n')
            flock.chmod(0o700)
            env = dict(os.environ, WDM_STATE=str(state), PATH=str(bin_dir) + os.pathsep + os.environ["PATH"])
            script = Path(__file__).resolve().parents[1] / "cloud" / "run.sh"
            with (state / "whatsapp-connection.lock").open("w") as lock:
                fcntl.flock(lock, fcntl.LOCK_EX)
                child = subprocess.Popen(["bash", str(script), "directory"], env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                try:
                    deadline = time.monotonic() + 5
                    while not (state / "lock-attempted").exists() and time.monotonic() < deadline:
                        time.sleep(0.01)
                    self.assertTrue((state / "lock-attempted").exists())
                    self.assertFalse((state / "bridge-started").exists())
                    fcntl.flock(lock, fcntl.LOCK_UN)
                    _, err = child.communicate(timeout=5)
                    self.assertEqual(child.returncode, 0, err)
                    self.assertTrue((state / "bridge-started").exists())
                finally:
                    fcntl.flock(lock, fcntl.LOCK_UN)
                    if child.poll() is None:
                        child.kill()
                    child.communicate()

    def test_missing_diagnostics_and_backfill_status_are_conservative(self):
        for status in (
            "no_anchor", "no_response", "request_failed", "empty_response",
            "unconfirmed_response", "unavailable", "partial_response",
        ):
            with self.subTest(status=status):
                self.assertTrue(is_partial(sync_diagnostics(health(status), True)))
        self.assertTrue(is_partial(sync_diagnostics({}, False)))
        self.assertTrue(is_partial(sync_diagnostics(health(gaps=2), False)))
        self.assertTrue(is_partial(sync_diagnostics(health(errors=1), False)))
        self.assertTrue(is_partial(sync_diagnostics(health("not_requested"), True)))
        self.assertFalse(is_partial(sync_diagnostics(health(), False)))
        self.assertFalse(is_partial(sync_diagnostics(health("response_received", received=3), True)))

    def test_cli_targeted_wait_uses_exact_chat_and_reports_partial(self):
        # Exercise the public CLI entry point, including argparse and polling,
        # without any live bridge or fixed-port access.
        states = [{"sync": {"status": "running"}}, {"sync": {
            "status": "partial", "diagnostics": sync_diagnostics(health("no_anchor"), True),
        }}]
        with (
            patch("sys.argv", ["dot_monitor.py", "sync", "--chat", CHAT, "--wait"]),
            patch("dot_monitor.call", side_effect=states) as call,
            patch("dot_monitor.time.sleep"),
            redirect_stdout(io.StringIO()) as out,
        ):
            dot_monitor.main()
        self.assertEqual(call.call_args_list[0].args, ("sync", {"chat": CHAT}))
        self.assertEqual(call.call_args_list[1].args, ("sync-status", {}))
        result = json.loads(out.getvalue())
        self.assertEqual(result["sync"]["status"], "partial")
        self.assertEqual(result["sync"]["diagnostics"]["backfill"]["status"], "no_anchor")

    def test_anchor_and_coverage_cli(self):
        with (
            patch("sys.argv", ["dot_monitor.py", "sync", "--chat", CHAT, "--anchor-id", "synthetic-anchor"]),
            patch("dot_monitor.call", return_value={"sync": {"status":"running"}}) as call,
            redirect_stdout(io.StringIO()),
        ):
            dot_monitor.main()
            self.assertEqual(call.call_args.args, ("sync", {"chat": CHAT, "anchor_id":"synthetic-anchor"}))
        with (
            patch("sys.argv", ["dot_monitor.py", "coverage", "--chat", CHAT]),
            patch("dot_monitor.call", return_value={"result": {"status": "unverified"}}) as call,
            redirect_stdout(io.StringIO()) as out,
        ):
            dot_monitor.main()
            self.assertEqual(call.call_args.args, ("coverage", {"chat": CHAT}))
            self.assertEqual(json.loads(out.getvalue())["result"]["status"], "unverified")
        value = health("unconfirmed_response")
        value["backfill"]["observed_records"] = 11
        diagnostics = sync_diagnostics(value, True)
        self.assertTrue(is_partial(diagnostics))
        self.assertEqual(diagnostics["backfill"]["observed_records"], 11)
        self.assertEqual(diagnostics["backfill"]["received_records"], 0)

    def test_cli_and_http_gateway_reject_unapproved_history(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            token = root / "read.token"
            token.write_text("r" * 48)
            (root / "panel.token").write_text("p" * 48)
            allow = root / "policy.json"
            allow.write_text(json.dumps({CHAT: "Synthetic"}))
            env = {
                "ALLOWLIST": str(allow),
                "INDEX_DB": str(root / "index.db"),
                "DOT_READ_TOKEN_FILE": str(token),
            }
            with patch.dict(os.environ, env):
                controller = Controller(root)
                server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
                server.controller = controller
                server.read_token = token.read_bytes()
                thread = threading.Thread(target=server.serve_forever, daemon=True)
                thread.start()

                def local_request(url, **kwargs):
                    return Request(url.replace(":8790", f":{server.server_port}"), **kwargs)

                try:
                    # Use the actual CLI and authenticated gateway; only the
                    # worker thread is disabled because this is a synthetic test.
                    with (
                        patch("dot_monitor.Request", side_effect=local_request),
                        patch.object(controller, "run", return_value=None),
                        patch("sys.argv", ["dot_monitor.py", "sync", "--chat", CHAT]),
                        redirect_stdout(io.StringIO()) as out,
                    ):
                        dot_monitor.main()
                    self.assertEqual(json.loads(out.getvalue())["sync"]["status"], "running")
                    with (
                        patch("dot_monitor.Request", side_effect=local_request),
                        patch("sys.argv", ["dot_monitor.py", "sync", "--chat", OTHER]),
                    ):
                        with self.assertRaises(SystemExit) as exc:
                            dot_monitor.main()
                        self.assertEqual(exc.exception.code, 1)
                    self.assertEqual(controller.backfill_chat, CHAT)
                    controller.task.join(1)
                finally:
                    server.shutdown()
                    server.server_close()
                    controller.close()

    def test_authorized_target_and_conflicting_concurrent_requests(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "panel.token").write_text("x" * 48)
            allow = root / "policy.json"
            allow.write_text(json.dumps({CHAT: "Synthetic group", OTHER: "Another group"}))
            with patch.dict(os.environ, {"ALLOWLIST": str(allow), "INDEX_DB": str(root / "index.db")}):
                controller = Controller(root)
                try:
                    with self.assertRaises(ValueError):
                        controller.start({"chat": "999@g.us"})
                    with self.assertRaises(ValueError):
                        controller.start({"chat": CHAT, "count": 10000})
                    with self.assertRaises(ValueError):
                        controller.start({"anchor_id":"synthetic"})
                    with self.assertRaises(ValueError):
                        controller.start({"chat":CHAT,"anchor_id":"invalid ID"})
                    with patch("monitor.control.threading.Thread.start"):
                        # Restore the controller fields without starting a real
                        # bridge on the owner's installed gateway.
                        self.assertEqual(controller.start({"chat": CHAT})["status"], "running")
                        self.assertEqual(controller.start({"chat": CHAT})["status"], "running")
                        self.assertEqual(controller.start()["status"], "running")
                        with self.assertRaises(ValueError):
                            controller.start({"chat": CHAT, "anchor_id":"different"})

                        with self.assertRaises(ValueError):
                            controller.start({"chat": OTHER})
                        controller.task = None
                finally:
                    controller.close()

    def test_explicit_anchor_rejects_older_bridge_before_connection(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "panel.token").write_text("x" * 48)
            allow = root / "policy.json"
            allow.write_text(json.dumps({CHAT:"Synthetic"}))
            with patch.dict(os.environ, {"ALLOWLIST":str(allow),"INDEX_DB":str(root / "index.db")}):
                controller = Controller(root)
                try:
                    with (
                        patch("monitor.control.subprocess.run", return_value=subprocess.CompletedProcess([], 0, b"{}", b"")),
                        patch("monitor.control.subprocess.Popen") as start,
                    ):
                        controller.run(CHAT, "anchor")
                    start.assert_not_called()
                    self.assertEqual(controller.state["status"], "partial")
                    self.assertEqual(controller.state["diagnostics"]["backfill"]["status"], "unsupported")
                finally:
                    controller.close()

    def test_final_index_pass_detects_late_crypto_gap(self):
        result = self.synthetic_run([health()], late_gap=True)
        self.assertEqual(result["status"], "partial")
        self.assertEqual(result["diagnostics"]["unresolved_decryptions"], 1)

    def test_diagnostic_wait_checks_backfill_result(self):
        states = [
            health("waiting"), health("waiting"),
            health("response_received", received=2),
            health("response_received", received=2),
            health("response_received", received=2),
        ]
        result = self.synthetic_run(states, targeted=True)
        self.assertEqual(result["status"], "completed")
        self.assertEqual(result["coverage"], "observed_delivery_only")
        self.assertEqual(result["diagnostics"]["backfill"]["received_records"], 2)

    def synthetic_run(self, health_states, late_gap=False, targeted=False):
        """Run the actual controller loop with only temporary synthetic stores."""
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "panel.token").write_text("x" * 48)
            (root / "logs").mkdir()
            allow = root / "policy.json"
            allow.write_text(json.dumps({CHAT: "Synthetic"}))
            source = root / "source.db"
            with closing(sqlite3.connect(source)) as db:
                bridge = Path(__file__).resolve().parents[1] / "bridge"
                for sql in ("schema.sql", "journal.sql"):
                    db.executescript((bridge / sql).read_text())
                db.execute("""CREATE TABLE dot_decrypt_gaps(
                    chat_jid TEXT, message_key BLOB, stamp INTEGER,
                    PRIMARY KEY(chat_jid,message_key))""")
                db.commit()
            env = {
                "ALLOWLIST": str(allow),
                "INDEX_DB": str(root / "index.db"),
                "MESSAGES_DB": str(source),
            }
            with patch.dict(os.environ, env):
                controller = Controller(root)
                try:
                    counter = 0
                    calls = 0

                    def fake_clock():
                        nonlocal counter
                        counter += 10
                        return counter

                    def fake_bridge(_route):
                        nonlocal calls
                        state = health_states[min(calls, len(health_states) - 1)]
                        calls += 1
                        with closing(database()) as db, db:
                            db.executemany("INSERT OR REPLACE INTO health VALUES(?,?)", (
                                ("index", "ok"), ("index_idle", "1"),
                                ("heartbeat", str(time.time())),
                            ))
                        return json.dumps(state).encode()

                    class Child:
                        def poll(self):
                            return None

                        def terminate(self):
                            if late_gap:
                                with closing(sqlite3.connect(source)) as db, db:
                                    db.execute("INSERT OR IGNORE INTO dot_decrypt_gaps VALUES(?,?,?)",
                                               (CHAT, b"synthetic digest", int(time.time())))

                        def wait(self, timeout):
                            return 0

                    with (
                        patch("monitor.control.bridge", side_effect=fake_bridge),
                        patch("monitor.control.subprocess.Popen", return_value=Child()) as start,
                        patch("monitor.control.time.monotonic", side_effect=fake_clock),
                        patch.object(controller.stop, "wait", return_value=False),
                    ):
                        controller.run(CHAT if targeted else None)
                    self.assertEqual(start.call_count, 2)
                    for call in start.call_args_list:
                        child_env = call.kwargs["env"]
                        if "serve" in call.args[0] and targeted:
                            self.assertEqual(child_env.get("WDM_BACKFILL_CHAT"), CHAT)
                        else:
                            self.assertNotIn("WDM_BACKFILL_CHAT", child_env)
                    result = json.loads((root / "last-cycle.json").read_text())
                    self.assertNotIn(CHAT, json.dumps(result))
                    from monitor.query import query
                    health_evidence = query("health", {})["result"]
                    self.assertEqual(health_evidence["last_cycle_status"], result["status"])
                    self.assertIsNotNone(health_evidence["last_cycle_finished_utc"])
                    self.assertIsNone(health_evidence["last_message_persisted_utc"])
                    if result["status"] == "completed":
                        self.assertEqual(health_evidence["last_completed_cycle_utc"], health_evidence["last_cycle_finished_utc"])
                    else:
                        self.assertIsNone(health_evidence["last_completed_cycle_utc"])

                    return result
                finally:
                    controller.close()

import json
import sys
import tempfile
import threading
import unittest
from contextlib import closing
from http.client import HTTPConnection
from http.server import ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

from monitor.api import Handler
from monitor.control import Controller
from monitor.db import database
from monitor.worker import process_one


class ControlTest(unittest.TestCase):
    def test_dot_can_sync_but_only_owner_can_edit(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            allow = folder / "policy.json"
            allow.write_text("{}")
            (folder / "panel.token").write_text("p" * 48)
            with patch.dict(
                "os.environ",
                {"ALLOWLIST": str(allow), "INDEX_DB": str(folder / "index.db")},
            ):
                controller = Controller(folder)
                self.addCleanup(controller.close)
                controller.catalog = {"123@g.us": "Equipe", "5511@lid": "Contato"}
                server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
                server.controller = controller
                server.read_token = b"r" * 48
                thread = threading.Thread(target=server.serve_forever, daemon=True)
                thread.start()

                def post(path, token, data, origin=False):
                    with closing(
                        HTTPConnection("127.0.0.1", server.server_port)
                    ) as conn:
                        headers = {
                            "Authorization": "Bearer " + token,
                            "Host": "127.0.0.1:8790",
                        }
                        if origin:
                            headers["Origin"] = "http://127.0.0.1:8790"
                        conn.request("POST", path, json.dumps(data), headers)
                        response = conn.getresponse()
                        return response.status, json.loads(response.read())

                try:
                    self.assertEqual(
                        post("/v1/panel", "r" * 48, {"action": "state"}, True)[0], 401
                    )
                    self.assertEqual(
                        post("/v1/panel", "p" * 48, {"action": "state"})[0], 401
                    )
                    self.assertEqual(
                        post("/v1/query", "r" * 48, {"action": "sync"})[0], 200
                    )
                    controller.task.join(5)
                    self.assertEqual(
                        post("/v1/query", "r" * 48, {"action": "sync-status"})[1][
                            "sync"
                        ]["status"],
                        "empty_allowlist",
                    )
                    state = post("/v1/panel", "p" * 48, {"action": "state"}, True)[1]
                    self.assertFalse(state["configured"])
                    self.assertEqual(state["selected"], [])
                    code, payload = post(
                        "/v1/panel",
                        "p" * 48,
                        {"action": "save", "selected": ["123@g.us"], "hourly": True},
                        True,
                    )
                    self.assertEqual(code, 200)
                    self.assertTrue(payload["configured"])
                    self.assertEqual(payload["selected"], ["123@g.us"])
                    self.assertTrue(controller.hourly())
                    self.assertEqual(
                        json.loads(allow.read_text()), {"123@g.us": "Equipe"}
                    )
                    self.assertEqual(
                        post("/v1/query", "r" * 48, {"action": "send"})[0], 400
                    )
                    args = {"chat": "123@g.us", "id": "selected"}
                    with closing(database()) as db, db:
                        for mid in ("selected", "untouched"):
                            db.execute(
                                "INSERT INTO docs(chat,id,timestamp,from_me,media) VALUES(?,?,'2024-01-01',0,'audio')",
                                (args["chat"], mid),
                            )
                        db.execute("INSERT INTO jobs(doc) SELECT row FROM docs")
                    with patch.object(controller, "start"):
                        self.assertEqual(
                            post(
                                "/v1/query",
                                "r" * 48,
                                {"action": "audio-status", "args": args},
                            )[1]["audio"]["status"],
                            "not_requested",
                        )
                        self.assertEqual(
                            post(
                                "/v1/query",
                                "r" * 48,
                                {
                                    "action": "transcribe",
                                    "args": {**args, "chat": "999@g.us"},
                                },
                            )[1]["audio"]["status"],
                            "unavailable",
                        )
                        with patch.dict(sys.modules, {"faster_whisper": None}):
                            error = post(
                                "/v1/query", "r" * 48,
                                {"action": "transcribe", "args": args},
                            )[1]["audio"]
                        self.assertEqual(error["status"], "unavailable")
                        self.assertEqual(error["reason"], "audio_configuration")
                        self.assertIn("faster-whisper", error["message"])
                        controller.start.assert_not_called()
                        with closing(database()) as db:
                            self.assertEqual(
                                db.execute("SELECT count(*) FROM audio_requests").fetchone()[0], 0
                            )
                        with patch("monitor.control.whisper_model_class"):
                            for _ in range(2):
                                self.assertEqual(
                                    post(
                                        "/v1/query",
                                        "r" * 48,
                                        {"action": "transcribe", "args": args},
                                    )[1]["audio"]["status"],
                                    "pending",
                                )
                    with (
                        closing(database()) as db,
                        patch.dict("os.environ", {"WDM_BOUNDED_CYCLE": "1"}),
                    ):
                        downloaded = []
                        download = lambda chat, mid: downloaded.append(mid)
                        transcribe = lambda _: ("prazo amanhã", "pt", "small")
                        self.assertTrue(process_one(db, download, transcribe))
                        self.assertFalse(process_one(db, download, transcribe))
                        self.assertEqual(downloaded, ["selected"])
                    reply = post(
                        "/v1/query", "r" * 48, {"action": "audio-status", "args": args}
                    )[1]
                    self.assertEqual(reply["audio"]["transcript"], "prazo amanhã")
                finally:
                    server.shutdown()
                    server.server_close()

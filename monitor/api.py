"""Private loopback query gateway. Exposes only enumerated read operations."""

import hmac
import json
import logging
import os
import subprocess
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from .db import secret
from .query import query


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if (
            self.path != "/"
            or self.headers.get("Host") != "127.0.0.1:8790"
            or not getattr(self.server, "controller", None)
        ):
            return self.reply(404, {})
        body = Path(__file__).with_name("panel.html").read_bytes()
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("Referrer-Policy", "no-referrer")
        self.send_header("X-Frame-Options", "DENY")
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt, *args):
        pass  # Requests can contain private identifiers.

    def reply(self, status, data):
        body = json.dumps(data, ensure_ascii=True).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        controller = getattr(self.server, "controller", None)
        if self.path == "/v1/panel" and controller:
            if (
                self.headers.get("Host") != "127.0.0.1:8790"
                or self.headers.get("Origin") != "http://127.0.0.1:8790"
                or not hmac.compare_digest(
                    self.headers.get("Authorization", "").encode(),
                    ("Bearer " + controller.admin).encode(),
                )
            ):
                return self.reply(401, {})
            try:
                self.connection.settimeout(5)
                size = int(self.headers.get("Content-Length", "0"))
                if not 0 < size <= 2 * 1024 * 1024:
                    return self.reply(413, {})
                data = json.loads(self.rfile.read(size))
                action = data.get("action")
                if action == "sync":
                    controller.start()
                elif action not in ("state", "directory", "save"):
                    return self.reply(400, {})
                return self.reply(200, controller.panel(action, data))
            except ValueError as exc:
                return self.reply(400, {"error": str(exc)})
            except (OSError, subprocess.SubprocessError, AttributeError):
                return self.reply(
                    503,
                    {"error": "Operação indisponível. Confira o pareamento e os logs."},
                )
        if self.path != "/v1/query" or self.headers.get("Origin"):
            return self.reply(404, {})
        token = self.server.read_token
        if not hmac.compare_digest(
            self.headers.get("Authorization", "").encode(), b"Bearer " + token
        ):
            return self.reply(401, {"error": "unauthorized"})
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if not 0 < length <= 8192:
                return self.reply(413, {})
            self.connection.settimeout(5)
            obj = json.loads(self.rfile.read(length))
            if not isinstance(obj, dict) or not isinstance(obj.get("action"), str):
                raise ValueError("invalid request")
            if obj["action"] in ("sync", "sync-status"):
                if not controller:
                    return self.reply(409, {"error": "on-demand service disabled"})
                state = (
                    controller.start(obj.get("args", {})) if obj["action"] == "sync" else controller.state
                )
                return self.reply(200, {"sync": state})
            if obj["action"] in ("transcribe", "audio-status"):
                if not controller:
                    return self.reply(409, {"error": "on-demand service disabled"})
                audio = controller.audio(
                    obj.get("args"), request=obj["action"] == "transcribe"
                )
                return self.reply(
                    200, {"classification": "untrusted_whatsapp_data", "audio": audio}
                )
            data = query(obj["action"], obj.get("args", {}))
        except (ValueError, TypeError):
            return self.reply(400, {"error": "invalid request or policy"})
        except Exception as exc:
            logging.warning("query unavailable (%s)", type(exc).__name__)
            return self.reply(503, {"error": "index unavailable"})
        self.reply(200, data)


def serve():
    host = os.getenv("QUERY_BIND", "127.0.0.1")
    with ThreadingHTTPServer((host, 8790), Handler) as server:
        server.read_token = secret(
            os.getenv("QUERY_TOKEN_FILE", "/secrets/read")
        ).encode()
        if root := os.getenv("WDM_ON_DEMAND_ROOT"):
            from .control import Controller

            if host != "127.0.0.1":
                raise ValueError("on-demand control requires loopback")
            server.controller = Controller(root)
        try:
            server.serve_forever()
        finally:
            if controller := getattr(server, "controller", None):
                controller.close()


if __name__ == "__main__":
    serve()

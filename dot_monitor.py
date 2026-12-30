"""Local client for reading messages, synchronizing and requesting individual transcripts."""

import argparse
import json
import os
import sys
import time
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def message_window(args, history=False):
    args = dict(args)
    recent = datetime.now(timezone.utc) - timedelta(days=7)
    if history:
        if not args.get("chat") or not args.get("keyword"):
            raise ValueError(
                "Historical search requires --chat and --keyword. Run one query per conversation."
            )
        return args
    start = args.get("start")
    if not start:
        args["start"] = recent.isoformat()
    else:
        parsed = datetime.fromisoformat(start)
        if parsed.tzinfo is None:
            parsed = parsed.replace(tzinfo=timezone.utc)
        if parsed < recent:
            args["start"] = recent.isoformat()
    end = args.get("end")
    if (
        end
        and datetime.fromisoformat(end).replace(
            tzinfo=datetime.fromisoformat(end).tzinfo or timezone.utc
        )
        <= recent
    ):
        raise ValueError(
            "This interval is outside the last 7 days. Use --history with --chat and --keyword."
        )
    return args


def call(action, args):
    default = (
        Path(os.getenv("LOCALAPPDATA", Path.home() / ".config"))
        / "WhatsAppDotMonitorClient"
        / "read.token"
    )
    token = Path(os.getenv("DOT_READ_TOKEN_FILE", default)).read_text("ascii").strip()
    req = Request(
        "http://127.0.0.1:8790/v1/query",
        data=json.dumps({"action": action, "args": args}).encode(),
        headers={
            "Authorization": "Bearer " + token,
            "Content-Type": "application/json",
        },
    )
    with build_opener(ProxyHandler({}), NoRedirect()).open(req, timeout=15) as resp:
        return json.load(resp)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    sub.add_parser("health")
    events = sub.add_parser("events", help="read new authorized event metadata without message content")
    events.add_argument("--since", default="0", help="last processed event cursor (decimal)")
    events.add_argument("--limit", type=int, default=30)
    coverage = sub.add_parser("coverage", help="observed index coverage of one exact authorized chat")
    coverage.add_argument("--chat", required=True)
    sync = sub.add_parser("sync", help="start local synchronization")
    sync.add_argument("--wait", action="store_true")
    sync.add_argument("--chat", help="request up to 50 earlier records for one authorized conversation")
    sync.add_argument("--anchor-id", help="optional locally stored recent message ID in the selected chat")
    sub.add_parser("sync-status")
    for action in ("transcribe", "audio-status"):
        audio = sub.add_parser(action)
        audio.add_argument("--chat", required=True)
        audio.add_argument("--id", required=True)
        if action == "transcribe":
            audio.add_argument("--wait", action="store_true")
    sub.add_parser("json", help="read a structured request from stdin")
    chats = sub.add_parser("chats")
    chats.add_argument("--name")
    chats.add_argument("--kind", choices=("group", "contact"))
    msgs = sub.add_parser("messages")
    for key in ("chat", "sender", "start", "end", "keyword", "id"):
        msgs.add_argument("--" + key)
    msgs.add_argument("--audio-only", action="store_true", default=None)
    msgs.add_argument(
        "--history",
        action="store_true",
        help="search older messages in one chat and by keyword",
    )
    for cmd in (msgs, chats):
        cmd.add_argument("--limit", type=int)
        cmd.add_argument("--offset", type=int)
    context = sub.add_parser("context")
    context.add_argument("--chat", required=True)
    context.add_argument("--id", required=True)
    context.add_argument("--radius", type=int)
    args = {k: v for k, v in vars(parser.parse_args()).items() if v is not None}
    action = args.pop("action")
    try:
        if action == "json":
            obj = json.load(sys.stdin)
            action, args = obj["action"], obj.get("args", {})
        if action == "messages":
            args = message_window(args, args.pop("history", False) is True)
        wait = args.pop("wait", False) if action in ("sync", "transcribe") else False
        result = call(action, args)
        if wait and action == "sync":
            deadline = time.monotonic() + 210
            while result["sync"]["status"] == "running" and time.monotonic() < deadline:
                time.sleep(3)
                result = call("sync-status", {})
        if wait and action == "transcribe":
            deadline = time.monotonic() + 195
            while (
                result["audio"]["status"] in ("pending", "running")
                and result["audio"].get("cycle") == "running"
                and time.monotonic() < deadline
            ):
                time.sleep(3)
                result = call("audio-status", args)
        print(json.dumps(result, ensure_ascii=True))
    except HTTPError as exc:
        parser.exit(1, f"Query failed (HTTP {exc.code}).\n")
    except ValueError as exc:
        parser.exit(1, f"{exc}\n")
    except (OSError, URLError, KeyError, TypeError, AttributeError):
        parser.exit(1, "Check request, local gateway and read credential.\n")


if __name__ == "__main__":
    main()

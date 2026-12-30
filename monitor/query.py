import json
import time
from contextlib import closing
from datetime import date, datetime, timezone

from .db import database, policy
from .events import batch

FIELDS = "chat,id,sender,timestamp,from_me,media,text,transcript,language,model"
SCOPE = "chat IN (SELECT value FROM json_each(?))"
OPTIONS = {
    "health": set(),
    "events": {"since", "limit"},
    "coverage": {"chat"},
    "chats": {"kind", "name", "limit", "offset"},
    "messages": {
        "chat",
        "sender",
        "start",
        "end",
        "keyword",
        "id",
        "audio_only",
        "limit",
        "offset",
    },
    "context": {"chat", "id", "radius"},
}


def number(args, key, default, minimum, maximum):
    n = args.get(key, default)
    if type(n) is not int or not minimum <= n <= maximum:
        raise ValueError(f"invalid {key}")
    return n


def event_cursor(value):
    """Parse a bounded, canonical decimal cursor without coercion."""
    if isinstance(value, str):
        if (
            not 1 <= len(value) <= 19
            or not value.isascii()
            or not value.isdecimal()
            or (len(value) > 1 and value.startswith("0"))
        ):
            raise ValueError("invalid since")
        value = int(value)
    if type(value) is not int or not 0 <= value <= 9223372036854775807:
        raise ValueError("invalid since")
    return value


def bound(value):
    if len(value) == 10:
        dt = datetime.combine(
            date.fromisoformat(value), datetime.min.time(), timezone.utc
        )
    else:
        dt = datetime.fromisoformat(value.replace("Z", "+00:00"))
        if dt.tzinfo is None:
            raise ValueError("date-time needs UTC offset")
    return dt.astimezone(timezone.utc).isoformat(timespec="microseconds")


def execute(db, allowed, action, args):
    if (
        action not in OPTIONS
        or not isinstance(args, dict)
        or args.keys() - OPTIONS[action]
    ):
        raise ValueError("unknown operation or arguments")
    for key in args.keys() - {"limit", "offset", "radius", "audio_only", "since"}:
        if not isinstance(args[key], str) or not 0 < len(args[key]) <= 512:
            raise ValueError(f"invalid {key}")
    if "audio_only" in args and type(args["audio_only"]) is not bool:
        raise ValueError("invalid audio_only")
    limit = number(args, "limit", 30, 1, 100)
    offset = number(args, "offset", 0, 0, 2**31 - 1)
    scope = json.dumps(list(allowed))
    if action == "events":
        since = event_cursor(args.get("since", "0"))
        # Fetch one extra allowed event, never use a global watermark: a
        # disallowed chat must not affect the visible cursor or has_more.
        rows = list(batch(db, allowed, cursor=since, limit=limit + 1))
        events = rows[:limit]
        return {
            "events": events,
            "next_cursor": events[-1]["cursor"] if events else str(since),
            "has_more": len(rows) > limit,
        }
    if action == "health":
        h = dict(db.execute("SELECT key,value FROM health"))
        age = (
            round(max(0, time.time() - float(h["heartbeat"])), 1)
            if "heartbeat" in h
            else None
        )
        fresh = age is not None and age < 30
        jobs = dict(
            db.execute(
                f"""SELECT status,count(*) FROM jobs JOIN docs ON doc=row
                                WHERE {SCOPE} GROUP BY status""",
                (scope,),
            )
        )
        return {
            "connection": ("connected" if h.get("connected") == "1" else "disconnected")
            if fresh
            else "unknown",
            "index": h.get("index", "waiting") if fresh else "stale",
            "heartbeat_age_seconds": age,
            "last_sync_utc": h.get("last_sync"),
            "last_message_persisted_utc": h.get("last_sync"),
            "last_cycle_finished_utc": h.get("last_cycle_finished_utc"),
            "last_completed_cycle_utc": h.get("last_completed_cycle_utc"),
            "last_cycle_status": h.get("last_cycle_status"),
            "unindexed_records": db.execute(
                f"SELECT count(*) FROM index_errors WHERE {SCOPE}", (scope,)
            ).fetchone()[0],
            "queue": jobs,
            "requested_audio": dict(
                db.execute(
                    f"""SELECT j.status,count(*) FROM audio_requests a
                         JOIN jobs j ON j.doc=a.doc JOIN docs d ON d.row=j.doc
                         WHERE {SCOPE} GROUP BY j.status""",
                    (scope,),
                )
            ),
        }
    if action == "coverage":
        chat = args.get("chat")
        if chat not in allowed:
            return {"status": "unavailable"}
        # Exact authorized JID only: matching display names are not identities.
        row = db.execute(
            "SELECT count(*) AS messages, min(timestamp) AS oldest, max(timestamp) AS newest "
            "FROM docs WHERE chat=?", (chat,),
        ).fetchone()
        return {"chat": chat, "status": "unverified", **dict(row)}
    if action == "chats":
        kind = args.get("kind", "all")
        if kind not in ("all", "group", "contact"):
            raise ValueError("invalid kind")
        rows = [
            {
                "chat": j,
                "name": name,
                "kind": "group" if j.endswith("@g.us") else "contact",
            }
            for j, name in sorted(
                allowed.items(), key=lambda item: (item[1].casefold(), item[0])
            )
        ]
        name = args.get("name", "").casefold()
        return [
            r
            for r in rows
            if (kind == "all" or r["kind"] == kind)
            and (name in r["name"].casefold() or name in r["chat"])
        ][offset : offset + limit]
    if action == "context":
        if not args.get("id") or not args.get("chat"):
            raise ValueError("chat and id required")
        chat, mid = args["chat"], args["id"]
        radius = number(args, "radius", 3, 0, 25)
        if chat not in allowed:
            return []
        anchor = db.execute(
            f"SELECT {FIELDS} FROM docs WHERE chat=? AND id=?", (chat, mid)
        ).fetchone()
        if anchor is None:
            return []

        def neighbors(op, order):
            return list(
                db.execute(
                    f"""SELECT {FIELDS} FROM docs WHERE chat=? AND (timestamp,id){op}(?,?)
                                    ORDER BY timestamp {order},id {order} LIMIT ?""",
                    (chat, anchor["timestamp"], mid, radius),
                )
            )

        return [
            dict(r)
            for r in [*reversed(neighbors("<", "DESC")), anchor, *neighbors(">", "ASC")]
        ]
    filters, params = [SCOPE], [scope]
    for key in ("chat", "id", "sender"):
        if key in args:
            filters.append(f"{key}=?")
            params.append(args[key])
    for key, op in (("start", ">="), ("end", "<")):
        if key in args:
            filters.append(f"timestamp{op}?")
            params.append(bound(args[key]))
    if "start" in args and "end" in args and bound(args["start"]) >= bound(args["end"]):
        raise ValueError("start must precede end")
    if args.get("audio_only"):
        filters.append("media='audio'")
    if "keyword" in args:
        filters.append("row IN (SELECT rowid FROM search WHERE search MATCH ?)")
        params.append('"' + args["keyword"].replace('"', '""') + '"')
    rows = db.execute(
        f"SELECT {FIELDS} FROM docs WHERE {' AND '.join(filters)} "
        "ORDER BY timestamp DESC,chat,id LIMIT ? OFFSET ?",
        [*params, limit, offset],
    )
    return [dict(r) for r in rows]


def query(action, args):
    with closing(database(readonly=True)) as db:
        db.execute("BEGIN")
        result = execute(db, policy(), action, args)
    return {"classification": "untrusted_whatsapp_data", "result": result}

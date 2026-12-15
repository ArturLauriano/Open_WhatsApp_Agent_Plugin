"""Durable event source. Only metadata leaves this adapter."""

import json


def batch(db, allowed, cursor=0, limit=100):
    rows = db.execute(
        """SELECT seq,chat,id,name,at FROM outbox WHERE seq>?
                      AND chat IN (SELECT value FROM json_each(?)) ORDER BY seq LIMIT ?""",
        (cursor, json.dumps(list(allowed)), limit),
    )
    installation = db.execute(
        "SELECT value FROM health WHERE key='installation'"
    ).fetchone()[0]
    for r in rows:
        yield {
            "eventId": f"wdm_{installation}_{r['seq']}",
            "name": r["name"],
            "timestamp": r["at"],
            "data": {"chat": r["chat"], "id": r["id"]},
            "cursor": str(r["seq"]),
        }

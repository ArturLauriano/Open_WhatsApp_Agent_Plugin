"""Exercise the optional transport with an ephemeral issuer key and synthetic data."""

import asyncio
import importlib.util
import os
import socket
import tempfile
import time
import unittest
from contextlib import closing
from pathlib import Path
from unittest.mock import patch

from monitor.db import database, initialize


@unittest.skipUnless(importlib.util.find_spec("mcp"), "install requirements-mcp.txt")
class MCPTests(unittest.IsolatedAsyncioTestCase):
    async def test_real_http_session_and_oauth(self):
        await self.exercise_http(False)

    async def test_opt_in_send_scope_with_generic_mcp_client(self):
        await self.exercise_http(True)

    async def exercise_http(self, enable_send):
        import httpx
        import jwt
        import uvicorn
        from cryptography.hazmat.primitives import serialization
        from cryptography.hazmat.primitives.asymmetric import rsa
        from mcp import ClientSession
        from mcp.client.streamable_http import streamable_http_client

        from monitor.remote import server

        key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        issuer, resource = "https://issuer.example", "https://monitor.example/mcp"
        claims = {
            "sub": "owner",
            "aud": resource,
            "iss": issuer,
            "exp": int(time.time()) + 300,
            "scope": "whatsapp.read",
        }

        def token(**changes):
            return jwt.encode({**claims, **changes}, key, algorithm="RS256")

        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            pub = folder / "pub.pem"
            pub.write_bytes(
                key.public_key().public_bytes(
                    serialization.Encoding.PEM,
                    serialization.PublicFormat.SubjectPublicKeyInfo,
                )
            )
            draft_dir = folder / "drafts"
            draft_dir.mkdir(mode=0o700)
            allow = folder / "policy.json"
            allow.write_text('{"123@g.us":"Equipe"}')
            with patch.dict(
                os.environ,
                {
                    "INDEX_DB": str(folder / "index.db"),
                    "ALLOWLIST": str(allow),
                    "OAUTH_PUBLIC_KEY": str(pub),
                    "MCP_RESOURCE": resource,
                    "OAUTH_ISSUER": issuer,
                    "OAUTH_OWNER_SUB": "owner",
                    "MCP_ALLOW_SEND": "1" if enable_send else "0",
                    "MCP_SEND_DIR": str(draft_dir),
                },
            ):
                with closing(database()) as db:
                    initialize(db)
                    for chat, msgid, body in (
                        ("123@g.us", "fixture-allowed", "Mensagem autorizada de teste"),
                        ("999@g.us", "fixture-denied", "Mensagem fora do escopo"),
                    ):
                        db.execute(
                            "INSERT INTO docs(chat,id,timestamp,from_me,text) VALUES(?,?,?,?,?)",
                            (chat, msgid, "2026-01-01T00:00:00Z", 0, body),
                        )
                    db.commit()
                with socket.socket() as sock:
                    sock.bind(("127.0.0.1", 0))
                    port = sock.getsockname()[1]
                    app = uvicorn.Server(
                        uvicorn.Config(
                            server().streamable_http_app(),
                            log_level="error",
                            access_log=False,
                        )
                    )
                    task = asyncio.create_task(app.serve(sockets=[sock]))
                    try:
                        async with asyncio.timeout(10):
                            while not app.started:
                                if task.done():
                                    await task
                                    self.fail("server exited")
                                await asyncio.sleep(0.02)
                        url = f"http://127.0.0.1:{port}/mcp"
                        async with httpx.AsyncClient(trust_env=False) as client:
                            metadata = await client.get(f"http://127.0.0.1:{port}/.well-known/oauth-protected-resource/mcp")
                            self.assertEqual(metadata.status_code, 200)
                            self.assertEqual(metadata.json()["scopes_supported"], ["whatsapp.read"])
                            resp = await client.post(url)
                            self.assertEqual(resp.status_code, 401)
                            self.assertIn(
                                "resource_metadata", resp.headers["www-authenticate"]
                            )
                            for invalid in (
                                token(sub="other"),
                                token(aud="other"),
                                token(iss="other"),
                                token(scope="other"),
                                token(scope="whatsapp.send"),
                                token(exp=0),
                            ):
                                resp = await client.post(
                                    url, headers={"Authorization": "Bearer " + invalid}
                                )
                                self.assertEqual(resp.status_code, 401)
                            client.headers["Authorization"] = "Bearer " + token()
                            async with streamable_http_client(
                                url, http_client=client
                            ) as (read, write, _):
                                async with ClientSession(read, write) as session:
                                    await session.initialize()
                                    tools = (await session.list_tools()).tools
                                    self.assertEqual(
                                        {t.name for t in tools},
                                        {"health", "messages", "context", "chats", "coverage"}
                                        | ({"prepare_send", "send_status"} if enable_send else set()),
                                    )
                                    self.assertTrue(
                                        all(t.annotations.readOnlyHint for t in tools if t.name != "prepare_send")
                                    )
                                    reply = await session.call_tool("coverage", {"chat":"123@g.us"})
                                    self.assertFalse(reply.isError)
                                    self.assertIn("unverified", reply.content[0].text)
                                    reply = await session.call_tool("coverage", {"chat":"999@g.us"})
                                    self.assertFalse(reply.isError)
                                    self.assertIn("unavailable", reply.content[0].text)
                                    reply = await session.call_tool(
                                        "chats", {"kind": "group"}
                                    )
                                    self.assertFalse(reply.isError)
                                    self.assertIn("123@g.us", reply.content[0].text)
                                    self.assertNotIn("999@g.us", reply.content[0].text)
                                    reply = await session.call_tool(
                                        "messages", {"chat": "123@g.us", "id": "fixture-allowed"}
                                    )
                                    self.assertFalse(reply.isError)
                                    self.assertIn("Mensagem autorizada de teste", reply.content[0].text)
                                    reply = await session.call_tool(
                                        "messages", {"chat": "999@g.us", "id": "fixture-denied"}
                                    )
                                    self.assertNotIn("Mensagem fora do escopo", reply.content[0].text)
                                    if enable_send:
                                        reply = await session.call_tool("prepare_send", {"request_id": "1"*32, "phone": "15550000001", "text": "Synthetic draft"})
                                        self.assertTrue(reply.isError)
                                        reply = await session.call_tool("send_status", {"request_id": "1"*32})
                                        self.assertTrue(reply.isError)
                            client.headers["Authorization"] = "Bearer " + token(scope="whatsapp.read whatsapp.send")
                            async with streamable_http_client(url,http_client=client) as (read,write,_):
                                async with ClientSession(read,write) as session:
                                    await session.initialize()
                                    if not enable_send:
                                        self.assertNotIn("prepare_send", {t.name for t in (await session.list_tools()).tools})
                                    else:
                                        import base64, json
                                        args = {"request_id":"2"*32,"phone":"15550000001","text":"Synthetic draft"}
                                        reply = await session.call_tool("prepare_send", args)
                                        self.assertFalse(reply.isError, reply.content)
                                        data = json.loads(reply.content[0].text)
                                        self.assertEqual(data["request_id"],args["request_id"])
                                        self.assertNotIn("Synthetic draft", reply.content[0].text)
                                        replay = await session.call_tool("prepare_send", args)
                                        self.assertFalse(replay.isError)
                                        self.assertEqual(json.loads(replay.content[0].text), data)
                                        changed = await session.call_tool("prepare_send",{**args,"text":"different"})
                                        self.assertTrue(changed.isError)
                                        status = await session.call_tool("send_status",{"request_id":args["request_id"]})
                                        self.assertFalse(status.isError)
                                        self.assertEqual(json.loads(status.content[0].text),data)
                                        attachment_args = {**args,"request_id":"3"*32,"attachment_name":"fixture.pdf","attachment_base64":base64.b64encode(b"%PDF-1.4 synthetic document").decode(),"attachment_mode":"document"}
                                        attachment = await session.call_tool("prepare_send",attachment_args)
                                        self.assertFalse(attachment.isError,attachment.content)
                                        invalid = await session.call_tool("prepare_send",{**attachment_args,"request_id":"4"*32,"attachment_name":"../fixture.pdf"})
                                        self.assertTrue(invalid.isError)
                                        self.assertNotIn("submit_send",{t.name for t in (await session.list_tools()).tools})
                                        from monitor.mcp_send import owner_send, SendStore
                                        mock_calls = []
                                        def synthetic_transport(encoded):
                                            mock_calls.append(json.loads(encoded))
                                            return {"status":"accepted_by_whatsapp"}
                                        store = SendStore(draft_dir)
                                        self.assertEqual(mock_calls, [])
                                        owner_send(store,args["request_id"],draft_dir,synthetic_transport,
                                            confirm=lambda prompt: prompt.split("type ")[-1].strip(),
                                            output=lambda _: None)
                                        status = await session.call_tool("send_status",{"request_id":args["request_id"]})
                                        self.assertEqual(json.loads(status.content[0].text)["status"],"accepted_by_whatsapp")
                                        self.assertEqual(mock_calls,[{"approval_id":"mcp_"+args["request_id"],"phone":args["phone"],"text":args["text"]}])


                    finally:
                        app.should_exit = True
                        await task

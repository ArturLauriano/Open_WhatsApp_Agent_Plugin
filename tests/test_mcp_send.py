import base64
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from monitor.mcp_send import SendStore, owner_send, digest


class SendTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.store = SendStore(self.root)
        self.req = "a" * 32
        self.calls = []

    def approve(self, prompt):
        return prompt.split("type ")[-1].strip()

    def transport(self, data):
        self.calls.append(json.loads(data))
        return {"status": "accepted_by_whatsapp"}

    def test_exact_owner_review_and_one_shot(self):
        p = self.store.prepare(self.req,"15555550123","hello")
        self.assertEqual(p,self.store.prepare(self.req,"15555550123","hello"))
        self.assertEqual(p["status"],"pending_owner_approval")
        with self.assertRaises(ValueError):
            self.store.prepare(self.req,"15555550123","changed")
        with self.assertRaises(ValueError):
            owner_send(self.store,self.req,self.root,self.transport,confirm=lambda _: "no",output=lambda _:None)
        self.assertEqual(self.calls,[])
        out = owner_send(self.store,self.req,self.root,self.transport,confirm=self.approve,output=lambda _:None)
        self.assertEqual(out["status"],"accepted_by_whatsapp")
        self.assertEqual(self.calls,[{"phone":"15555550123","text":"hello","approval_id":"mcp_"+self.req}])
        with self.assertRaises(ValueError):
            owner_send(self.store,self.req,self.root,self.transport,confirm=self.approve,output=lambda _:None)
        self.assertEqual(len(self.calls),1)

    def test_document_and_photo_and_bounded_input(self):
        for mode, payload in (("document",b"synthetic pdf"),("photo",b"\x89PNG\r\n\x1a\nfixture")):
            req = ("b" if mode=="document" else "c")*32
            p = self.store.prepare(req,"15555550123","", "test.png", base64.b64encode(payload).decode(),mode)
            def sender(data):
                obj=json.loads(data)
                path=self.root/"outbound-staging"/"test.png"
                self.assertEqual(path.read_bytes(),payload)
                self.assertEqual(obj["attachment"]["sha256"],digest(payload))
                return {"status":"accepted_by_whatsapp"}
            self.assertEqual(owner_send(self.store,req,self.root,sender,confirm=self.approve,output=lambda _:None)["status"],"accepted_by_whatsapp")
            self.assertFalse((self.root/"outbound-staging"/"test.png").exists())
        for args in (
            ("../bad", "YQ==","document"), ("a","%%%","document"),
            ("a","YQ==","photo"),("a","YQ==","unknown"),("a","A"*(12*1024*1024),"document"),
        ):
            with self.assertRaises(ValueError):
                self.store.prepare(self.req,"15555550123","",*args)

    def test_expiry_and_unknown_no_replay(self):
        with patch("monitor.mcp_send.time.time",return_value=1000):
            self.store.prepare(self.req,"15555550123","one")
        with patch("monitor.mcp_send.time.time",return_value=2000):
            self.assertEqual(self.store.status(self.req)["status"],"expired")
            with self.assertRaises(ValueError):
                owner_send(self.store,self.req,self.root,self.transport,confirm=self.approve,output=lambda _:None)
        req="d"*32
        self.store.prepare(req,"15555550123","two")
        def failing(data):
            raise OSError("synthetic uncertain")
        with self.assertRaises(OSError):
            owner_send(self.store,req,self.root,failing,confirm=self.approve,output=lambda _:None)
        self.assertEqual(self.store.status(req)["status"],"attempt_unknown")
        with self.assertRaises(ValueError):
            owner_send(self.store,req,self.root,self.transport,confirm=self.approve,output=lambda _:None)

    def test_collision_does_not_delete_existing_file(self):
        root=self.root/"outbound-staging"
        root.mkdir(mode=0o700)
        existing=root/"a.pdf"
        existing.write_bytes(b"existing")
        self.store.prepare(self.req,"15555550123","", "a.pdf","YQ==","document")
        with self.assertRaises(FileExistsError):
            owner_send(self.store,self.req,self.root,self.transport,confirm=self.approve,output=lambda _:None)
        self.assertEqual(existing.read_bytes(),b"existing")
        self.assertEqual(self.store.status(self.req)["status"],"pending_owner_approval")


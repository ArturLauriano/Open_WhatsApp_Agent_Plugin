import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

if sys.platform.startswith("linux"):
    from monitor.setup_panel import apply_selection, export_panel


@unittest.skipUnless(sys.platform.startswith("linux"), "Linux offline setup")
class SetupPanelTests(unittest.TestCase):
    def test_private_export_and_explicit_one_time_save(self):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            folder = root / "policy"
            folder.mkdir()
            allow = folder / "allowlist.json"
            allow.write_text("{}")
            export = root / "picker.html"
            returned = root / "choice.json"
            sample = {
                "5511999999999@s.whatsapp.net": "Ana </script><script>alert(1)</script>",
                "123@g.us": "Grupo teste",
            }
            command = subprocess.CompletedProcess([], 0, json.dumps(sample).encode())
            with patch.dict(os.environ, {"ALLOWLIST": str(allow)}), patch(
                "monitor.setup_panel.subprocess.run", return_value=command
            ):
                export_panel(root, export, allow)
            self.assertEqual(allow.read_text(), "{}")
            html = export.read_text()
            self.assertNotIn("5511999999999@s.whatsapp.net", html)
            self.assertNotIn("123@g.us", html)
            self.assertNotIn("</script><script>alert", html)
            self.assertIn("connect-src 'none'", html)
            raw = re.search(r'id="setup-data">(.*?)</script>', html).group(1)
            payload = json.loads(raw)
            rows = payload["directory"]
            contact = next(k for k in rows if k.startswith("c"))
            group = next(k for k in rows if k.startswith("g"))
            self.assertEqual(rows[contact], sample["5511999999999@s.whatsapp.net"])
            self.assertFalse(payload["configured"])
            self.assertEqual(payload["selected"], [])
            returned.write_text(json.dumps({"request": "wrong", "selected": [contact]}))
            with self.assertRaisesRegex(ValueError, "expired"):
                apply_selection(root, returned, allow)
            returned.write_text(json.dumps({"request": payload["request"], "selected": [group]}))
            self.assertEqual(apply_selection(root, returned, allow), 1)
            self.assertEqual(json.loads(allow.read_text()), {"123@g.us": "Grupo teste"})
            self.assertFalse(json.loads((root / "sync-settings.json").read_text()))
            with self.assertRaisesRegex(ValueError, "no open"):
                apply_selection(root, returned, allow)

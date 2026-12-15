import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest


ROOT = Path(__file__).resolve().parents[1]


@unittest.skipUnless(sys.platform.startswith("linux") and shutil.which("bash"), "Linux Bash setup")
class CloudSetupTests(unittest.TestCase):
    def test_creates_private_empty_policy_and_preserves_existing_policy(self):
        with TemporaryDirectory() as tmp:
            state = Path(tmp) / "state"
            env = {**os.environ, "WDM_STATE": str(state), "WDM_PYTHON": sys.executable}

            def init():
                subprocess.run(
                    ["bash", "cloud/run.sh", "init"], check=True, cwd=ROOT, env=env
                )

            init()
            self.assertEqual(stat.S_IMODE(state.stat().st_mode), 0o700)
            policy = state / "policy" / "allowlist.json"
            token = state / "read.token"
            self.assertEqual(policy.read_text(), "{}\n")
            self.assertEqual(stat.S_IMODE(policy.stat().st_mode), 0o600)
            self.assertEqual(stat.S_IMODE(token.stat().st_mode), 0o600)
            original_token = token.read_bytes()
            self.assertEqual(len(original_token.strip()), 64)
            authorized = '{"123@g.us": "Synthetic"}'
            policy.write_text(authorized)
            init()
            self.assertEqual(policy.read_text(), authorized)
            self.assertEqual(token.read_bytes(), original_token)
            self.assertFalse((state / "session" / "whatsapp.db").exists())

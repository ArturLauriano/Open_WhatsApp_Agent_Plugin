"""Synthetic operator wrapper test; the mock cannot connect or send."""
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest

ROOT = Path(__file__).resolve().parents[1]


@unittest.skipUnless(sys.platform.startswith("linux") and shutil.which("bash"), "Linux Bash operator")
class OutboundStatusTests(unittest.TestCase):
    def test_status_preserves_request_and_works_without_session_or_policy(self):
        with TemporaryDirectory() as tmp:
            state = Path(tmp) / "state"
            bridge = state / "app" / "bridge"
            bridge.parent.mkdir(parents=True)
            bridge.write_text('''#!/usr/bin/env bash
set -eu
[[ "$1" = send-status ]]
[[ "$WDM_OUTBOUND_JOURNAL" = "$WDM_ON_DEMAND_ROOT/outbound" ]]
cat
exit 17
''')
            bridge.chmod(0o700)
            env = {**os.environ, "WDM_STATE": str(state), "WDM_PYTHON": sys.executable}
            result = subprocess.run(
                ["bash", "cloud/run.sh", "send-status"], cwd=ROOT, env=env,
                input=b"Synthetic_approval_001\n", capture_output=True
            )
            self.assertEqual(result.returncode, 17)
            self.assertEqual(result.stdout, b"Synthetic_approval_001\n")
            self.assertFalse((state / "session").exists())
            self.assertFalse((state / "policy").exists())
            self.assertFalse((state / "whatsapp-connection.lock").exists())

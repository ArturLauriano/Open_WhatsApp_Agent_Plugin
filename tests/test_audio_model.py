"""Opt-in ASR smoke test using a local audio fixture chosen by the operator."""

import os
import unittest
from pathlib import Path

from monitor.worker import Transcriber


@unittest.skipUnless(
    os.getenv("WDM_TEST_AUDIO"), "set WDM_TEST_AUDIO to a synthetic speech file"
)
class ModelTest(unittest.TestCase):
    def test_local_inference(self):
        text, language, model = Transcriber()(
            Path(os.environ["WDM_TEST_AUDIO"]).read_bytes()
        )
        self.assertTrue(text.strip())
        self.assertTrue(language)
        self.assertEqual(model, os.getenv("WHISPER_MODEL", "small"))
        if word := os.getenv("WDM_TEST_WORD"):
            self.assertIn(word.casefold(), text.casefold())

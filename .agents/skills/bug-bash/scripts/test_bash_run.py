# SPDX-License-Identifier: Apache-2.0
"""Offline tests. Run from the repository root with python3 -B."""
import io
import json
import shutil
import sys
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

import bash_run


class BashRunTest(unittest.TestCase):
    def invoke(self, *args):
        output = io.StringIO()
        with patch.object(sys, "argv", ["bash_run.py", *map(str, args)]), redirect_stdout(output):
            bash_run.main()
        return output.getvalue().strip()

    def start(self, *args):
        self.run_dir = Path(self.invoke("start", *args))
        self.addCleanup(shutil.rmtree, self.run_dir)
        self.batch = self.run_dir / "batch.jsonl"
        return self.command("status")

    def command(self, command, *args):
        return json.loads(self.invoke(command, self.run_dir, *args))

    def accept(self, *titles, **overrides):
        sample = dict(area="Console", proof="Test", severity=2, steps="Open the menu",
                      expected="Show the menu", actual="No menu", evidence="Zero menu items",
                      source="docs/repository-qa-contract.md:1")
        self.batch.write_text(bash_run.dump([dict(sample, title=t, **overrides) for t in titles]))
        return self.command("accept", self.batch)

    def test_default_and_elapsed_time(self):
        with patch.object(bash_run.time, "time", return_value=100):
            status = self.start()
            self.assertEqual((status["count"], status["secondsLeft"], status["workers"]), (500, 3600, 12))
            self.accept("restore menu")
        with patch.object(bash_run.time, "time", return_value=3700):
            self.assertEqual(self.accept("another finding")["accepted"], 1)
            self.assertEqual(self.command("finish")["stop"], "time")

    def test_limit_and_duplicate_titles(self):
        self.assertIsNone(self.start("--count", 2)["deadline"])
        status = self.accept("restore menu", "Restore   MENU", "repair search", "excess")
        self.assertEqual((status["stop"], status["accepted"]), ("count", 2))
        self.command("finish")
        with self.assertRaisesRegex(SystemExit, "frozen"):
            self.accept("late result")

    def test_custom_stop_and_proof(self):
        status = self.start("--until", "journeys covered")
        self.assertIsNone(status["count"])
        self.assertIsNone(status["deadline"])
        with self.assertRaisesRegex(SystemExit, "evidence"):
            self.accept("untested", proof="Code")
        with self.assertRaisesRegex(SystemExit, "source line"):
            self.accept("bad source", source="docs/repository-qa-contract.md:0")
        self.assertEqual(self.command("finish", "--reason", "covered")["stop"], "covered")

    def test_resume_and_remote_checks(self):
        self.assertIsNone(self.start("--duration", "5m")["count"])
        self.accept("restore menu", "repair search")
        self.command("finish", "--reason", "covered")
        drafts = bash_run.lines(self.run_dir / "drafts.jsonl")
        rows = [dict(marker=d["marker"], title=d["title"], key=f"AI-{i}", status="Triage",
                     url=f"https://linear.app/delinoio/issue/AI-{i}") for i, d in enumerate(drafts, 1)]

        def reconcile(*snapshot):
            self.batch.write_text(bash_run.dump(snapshot))
            return self.command("reconcile", self.batch)

        first, second = rows
        self.assertEqual(reconcile(first)["unmatched"], 1)
        for error, data in [
            ("lost", [second]),
            ("duplicate", [first, first]),
            ("duplicate", [first, dict(second, key=first["key"])]),
            ("team", [dict(first, key="ENG-1")]),
            ("status", [dict(first, status="Backlog")]),
            ("URL", [dict(first, url=second["url"])]),
        ]:
            with self.subTest(error=error), self.assertRaisesRegex(SystemExit, error):
                reconcile(*data)
        self.assertEqual(reconcile(second, first), {"verified": 2, "unmatched": 0})
        self.assertEqual(bash_run.lines(self.run_dir / "unmatched.jsonl"), [])


if __name__ == "__main__":
    unittest.main()

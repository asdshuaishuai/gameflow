#!/usr/bin/env python3
"""real_loop_driver.py 的纯函数单测（不需要 Core / agent）。

只测那些"看一眼就知道对错"的逻辑：
  - stage_status：读不到 / 坏 JSON / 正常
  - load_review_warnings：无目录 / 空目录 / 正常 / 坏文件

状态分支本身（打不通就得起 Core）交给真实链路验证。
"""
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from real_loop_driver import load_review_warnings, stage_status


class StageStatusTest(unittest.TestCase):
    def test_missing_file_returns_empty(self):
        with tempfile.TemporaryDirectory() as d:
            self.assertEqual(stage_status(d, 1), "")

    def test_normal(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "gameflow" / "stages"
            p.mkdir(parents=True)
            (p / "03.json").write_text(json.dumps({"status": "signable"}))
            self.assertEqual(stage_status(d, 3), "signable")

    def test_broken_json_returns_empty(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "gameflow" / "stages"
            p.mkdir(parents=True)
            (p / "01.json").write_text("{not json")
            self.assertEqual(stage_status(d, 1), "")


class LoadReviewWarningsTest(unittest.TestCase):
    def _write(self, d, stage, body):
        p = Path(d) / "gameflow" / "reviews" / str(stage)
        p.mkdir(parents=True, exist_ok=True)
        (p / "r1.json").write_text(body)

    def test_missing_dir_returns_empty(self):
        with tempfile.TemporaryDirectory() as d:
            self.assertEqual(load_review_warnings(d, 1), [])

    def test_reads_warnings(self):
        with tempfile.TemporaryDirectory() as d:
            self._write(d, 1, json.dumps({"warnings": ["w1", "w2"]}))
            self.assertEqual(load_review_warnings(d, 1), ["w1", "w2"])

    def test_no_warnings_field(self):
        with tempfile.TemporaryDirectory() as d:
            self._write(d, 1, json.dumps({"verdict": "pass"}))
            self.assertEqual(load_review_warnings(d, 1), [])

    def test_broken_json_returns_empty(self):
        with tempfile.TemporaryDirectory() as d:
            self._write(d, 1, "{broken")
            self.assertEqual(load_review_warnings(d, 1), [])

    def test_picks_latest_round(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "gameflow" / "reviews" / "1"
            p.mkdir(parents=True)
            (p / "r1.json").write_text(json.dumps({"warnings": ["old"]}))
            (p / "r2.json").write_text(json.dumps({"warnings": ["new"]}))
            self.assertEqual(load_review_warnings(d, 1), ["new"])


if __name__ == "__main__":
    unittest.main(verbosity=2)

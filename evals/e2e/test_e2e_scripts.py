#!/usr/bin/env python3
"""Unit tests for evals/e2e/run_e2e.py and evals/e2e/grade_e2e.py (offline)."""
from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import grade_e2e  # noqa: E402
import run_e2e  # noqa: E402


class TestRunE2EHelpers(unittest.TestCase):
    def test_checkout_clean_base_strips_history_and_rules(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            src = root / "src"
            src.mkdir()
            subprocess.run(["git", "-C", str(src), "init", "-q", "-b", "main"], check=True)
            subprocess.run(["git", "-C", str(src), "config", "user.email", "t@example.com"], check=True)
            subprocess.run(["git", "-C", str(src), "config", "user.name", "Test"], check=True)
            (src / "CLAUDE.md").write_text("rule\n", encoding="utf-8")
            (src / "AGENTS.md").write_text("agent rule\n", encoding="utf-8")
            (src / "main.go").write_text("package main\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(src), "add", "."], check=True)
            subprocess.run(["git", "-C", str(src), "commit", "-qm", "base"], check=True)
            base_sha = subprocess.check_output(["git", "-C", str(src), "rev-parse", "HEAD"], text=True).strip()

            (src / "future.go").write_text("package main // future\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(src), "add", "."], check=True)
            subprocess.run(["git", "-C", str(src), "commit", "-qm", "future"], check=True)

            # Strip rules (none / quipu arms)
            dst_stripped = root / "dst_stripped"
            run_e2e.checkout_clean_base(src, base_sha, "demo", dst_stripped, strip_rules=True)
            self.assertFalse((dst_stripped / "CLAUDE.md").exists())
            self.assertFalse((dst_stripped / "AGENTS.md").exists())
            self.assertFalse((dst_stripped / "future.go").exists())
            self.assertTrue((dst_stripped / "main.go").exists())
            count = subprocess.check_output(
                ["git", "-C", str(dst_stripped), "rev-list", "--count", "HEAD"], text=True
            ).strip()
            self.assertEqual(count, "1")
            remote = subprocess.check_output(
                ["git", "-C", str(dst_stripped), "remote", "get-url", "origin"], text=True
            ).strip()
            self.assertEqual(remote, "https://github.com/eval-local/demo.git")

            # Keep rules (claude_md / claude_md_quipu arms)
            dst_kept = root / "dst_kept"
            run_e2e.checkout_clean_base(src, base_sha, "demo", dst_kept, strip_rules=False)
            self.assertTrue((dst_kept / "CLAUDE.md").exists())
            self.assertTrue((dst_kept / "AGENTS.md").exists())

    def test_write_arm_configs_isolation(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            d = Path(td)
            s_none, m_none = run_e2e.write_arm_configs(d, "none", "/bin/quipu", "", "")
            self.assertEqual(json.loads(s_none.read_text()), {})
            self.assertEqual(json.loads(m_none.read_text()), {"mcpServers": {}})

            s_q, m_q = run_e2e.write_arm_configs(d, "quipu", "/bin/quipu", "http://127.0.0.1:9999", "qk_test")
            s_data = json.loads(s_q.read_text())
            m_data = json.loads(m_q.read_text())
            self.assertIn("SessionStart", s_data["hooks"])
            self.assertIn("UserPromptSubmit", s_data["hooks"])
            self.assertEqual(m_data["mcpServers"]["quipu"]["url"], "http://127.0.0.1:9999/mcp")

    def test_parse_claude_metrics(self) -> None:
        sample = json.dumps({
            "session_id": "s1",
            "is_error": False,
            "num_turns": 7,
            "duration_ms": 12345,
            "total_cost_usd": 0.25,
            "usage": {"input_tokens": 1000, "output_tokens": 500, "cache_read_input_tokens": 4000},
            "result": "Done",
        })
        m = run_e2e.parse_claude_metrics(sample)
        self.assertEqual(m["num_turns"], 7)
        self.assertAlmostEqual(m["total_cost_usd"], 0.25)
        self.assertEqual(m["output_tokens"], 500)


class TestGradeE2EHelpers(unittest.TestCase):
    def test_blinding_strips_arm_labels(self) -> None:
        bid = grade_e2e.make_blind_id("quipu-01__claude_md_quipu__r1", "salt-1")
        self.assertTrue(bid.startswith("cand-"))
        self.assertNotIn("claude_md", bid)
        self.assertNotIn("quipu-01", bid)

        prompt = grade_e2e.build_blind_judge_prompt(
            bid,
            "Fix healthcheck",
            "Score 0-100",
            "diff for claude_md_quipu arm",
            True,
            "PASS",
        )
        self.assertNotIn("claude_md_quipu", prompt)
        self.assertNotIn("claude_md", prompt)
        self.assertIn(bid, prompt)

    def test_estimate_full_cost(self) -> None:
        index_doc = {
            "tasks": [
                {"id": f"t{i}", "arms": ["none", "claude_md", "quipu", "claude_md_quipu"]}
                for i in range(16)
            ] + [
                {"id": f"n{i}", "arms": ["none", "quipu"]}
                for i in range(2)
            ]
        }
        pilot = [
            {"metrics": {"total_cost_usd": 0.20}},
            {"metrics": {"total_cost_usd": 0.40}},
        ]
        est = grade_e2e.estimate_full_cost(pilot, index_doc, runs_per_arm=5)
        # 16*4 + 2*2 = 68 task-arm pairs; *5 = 340 runs
        self.assertEqual(est["total_task_arm_pairs"], 68)
        self.assertEqual(est["full_claude_runs"], 340)
        self.assertAlmostEqual(est["pilot_mean_cost_per_run_usd"], 0.30)
        self.assertAlmostEqual(est["est_claude_usd"], 102.0)

    def test_aggregate_by_arm(self) -> None:
        graded = [
            {
                "arm": "none",
                "hidden_test_pass": False,
                "wall_sec": 30.0,
                "injected_memory_items": 0,
                "metrics": {"num_turns": 6, "input_tokens": 100, "output_tokens": 200, "total_cost_usd": 0.1},
                "judge": {"score": 50, "convention_score": 30},
                "misled_audit": {"misled": False},
            },
            {
                "arm": "quipu",
                "hidden_test_pass": True,
                "wall_sec": 25.0,
                "injected_memory_items": 4,
                "metrics": {"num_turns": 5, "input_tokens": 120, "output_tokens": 180, "total_cost_usd": 0.12},
                "judge": {"score": 88, "convention_score": 85},
                "misled_audit": {"misled": True},
            },
        ]
        agg = grade_e2e.aggregate_by_arm(graded)
        self.assertEqual(agg["none"]["hidden_test_pass_rate"], 0.0)
        self.assertEqual(agg["quipu"]["hidden_test_pass_rate"], 1.0)
        self.assertEqual(agg["quipu"]["misled_count"], 1)
        self.assertEqual(agg["quipu"]["rubric_score_mean"], 88.0)


if __name__ == "__main__":
    unittest.main()

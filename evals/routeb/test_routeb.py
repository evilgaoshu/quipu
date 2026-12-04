#!/usr/bin/env python3
"""Unit tests for evals/routeb/adjudicate.py and evals/routeb/score.py.

Run with: python3 -I -m unittest discover -s evals/routeb -p 'test_*.py'
"""

from __future__ import annotations

import csv
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import adjudicate  # noqa: E402
import score  # noqa: E402


class TestRouteBScripts(unittest.TestCase):
    def test_stratified_sample_covers_every_stratum(self) -> None:
        rows = []
        seq = 0
        for date in ("2026-12-02", "2026-12-03"):
            for kind in ("fact", "decision", "procedure"):
                for i in range(10):
                    seq += 1
                    rows.append({
                        "row_id": f"quipu-{date}-{seq:03d}",
                        "repo": "quipu",
                        "date": date,
                        "kind": kind,
                        "rendered_line": f"- rule {seq}",
                        "overlap": {"status": "novel", "score": 0.1},
                    })
        sampled, manifest = adjudicate.stratified_sample(rows, max_rows=18, seed=42)
        self.assertTrue(manifest["sampled"])
        self.assertEqual(len(sampled), 18)
        strata = {(r["repo"], r["date"], r["kind"]) for r in sampled}
        self.assertEqual(len(strata), 6)

    def test_generate_and_score_verdicts(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tdir = Path(tmp)
            changes = [
                {
                    "row_id": "quipu-2026-12-02-001",
                    "repo": "quipu",
                    "date": "2026-12-02",
                    "commit_sha": "abc12345",
                    "target_file": "CLAUDE.md",
                    "diff_op": "add",
                    "kind": "procedure",
                    "memory_id": "m1",
                    "rendered_line": "- Pass --tools \"\" to ClaudeRunner.",
                    "session_key": "sess-1",
                    "session_source": "antigravity-cli",
                    "is_subagent": False,
                    "evidence": "Always pass --tools \"\" to avoid bloat.",
                    "overlap": {"status": "novel", "score": 0.1},
                },
                {
                    "row_id": "quipu-2026-12-02-002",
                    "repo": "quipu",
                    "date": "2026-12-02",
                    "commit_sha": "abc12345",
                    "target_file": "CLAUDE.md",
                    "diff_op": "add",
                    "kind": "fact",
                    "memory_id": "m2",
                    "rendered_line": "- Run tests on de.",
                    "session_key": "sess-1",
                    "session_source": "antigravity-cli",
                    "is_subagent": False,
                    "evidence": "Run go test on de.",
                    "overlap": {
                        "status": "exact_or_near_dup",
                        "score": 0.85,
                        "best_file": "CLAUDE.md",
                        "best_line_no": 112,
                        "best_section": "构建与测试",
                        "best_line": "编译、测试都在 de 上",
                    },
                },
                {
                    "row_id": "quipu-2026-12-03-001",
                    "repo": "quipu",
                    "date": "2026-12-03",
                    "commit_sha": "def67890",
                    "target_file": "CLAUDE.md",
                    "diff_op": "add",
                    "kind": "decision",
                    "memory_id": "m3",
                    "rendered_line": "- Keep head+tail truncation 200+400.",
                    "session_key": "sess-2",
                    "session_source": "antigravity-cli",
                    "is_subagent": False,
                    "evidence": "Head+tail recovers 60% of test failures.",
                    "overlap": {"status": "novel", "score": 0.05},
                },
            ]
            (tdir / "daily_changes.jsonl").write_text(
                "\n".join(json.dumps(c, ensure_ascii=False) for c in changes) + "\n",
                encoding="utf-8",
            )
            summary = {
                "project": "quipu",
                "llm_model": "deepseek-v4.1-flash",
                "by_day": [
                    {"date": "2026-12-02", "pr_total_changed_entries": 2, "pr_added_markdown_lines": 5},
                    {"date": "2026-12-03", "pr_total_changed_entries": 1, "pr_added_markdown_lines": 1},
                ],
            }
            (tdir / "summary.json").write_text(json.dumps(summary), encoding="utf-8")

            res = adjudicate.generate(tdir, tdir, max_rows=100, allow_in_repo=True)
            self.assertTrue(Path(res["html_path"]).exists())
            self.assertTrue(Path(res["csv_path"]).exists())

            # Simulate author filling in CSV: 2 accepted (66.7%), 1 rejected as "已有" (0% wrong/harmful).
            rows = score.load_csv(Path(res["csv_path"]))
            rows[0]["decision"] = "接受"
            rows[1]["decision"] = "拒绝"
            rows[1]["reject_reason"] = "已有（CLAUDE.md 里已经写了）"
            rows[2]["decision"] = "小改后接受"
            filled = tdir / "filled.csv"
            with filled.open("w", encoding="utf-8-sig", newline="") as fh:
                w = csv.DictWriter(fh, fieldnames=adjudicate.CSV_COLUMNS)
                w.writeheader()
                w.writerows(rows)

            scored = score.score(score.load_csv(filled), summary=summary)
            self.assertEqual(scored["verdict"], "路线 B 成立")
            self.assertAlmostEqual(scored["overall"]["accept_rate"], 2 / 3, places=3)
            self.assertEqual(scored["wrong_or_harmful"]["share_of_rejected"], 0.0)
            self.assertEqual(scored["daily_pr"]["max_entries_per_day"], 2)
            md = score.format_markdown(scored)
            self.assertIn("路线 B 成立", md)
            self.assertIn("93.0%", md)

            # Edge case: >=60% accepted but wrong/harmful > 5% of rejected -> conditional.
            rows[1]["reject_reason"] = "错误或有害"
            scored_harm = score.score(rows, summary=summary)
            self.assertIn("有条件成立", scored_harm["verdict"])

            # Edge case: <40% accepted -> 不成立.
            rows[2]["decision"] = "拒绝"
            rows[2]["reject_reason"] = "太泛（模板化的废话）"
            scored_fail = score.score(rows, summary=summary)
            self.assertEqual(scored_fail["verdict"], "不成立")


if __name__ == "__main__":
    unittest.main()

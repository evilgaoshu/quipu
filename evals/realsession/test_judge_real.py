#!/usr/bin/env python3
"""Offline unit tests for evals/realsession/judge_real.py."""
import json
import os
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import judge_real as jr  # noqa: E402


class TestJudgeReal(unittest.TestCase):
    def test_near_duplicate_clusters_cosine_and_jaccard(self):
        mems = [
            {"id": "m1", "project": "quipu", "content": "Always run gofmt and go vet before commit", "vector": [1.0, 0.0, 0.0]},
            {"id": "m2", "project": "quipu", "content": "Run gofmt and go vet prior to committing", "vector": [0.99, 0.14, 0.0]},
            {"id": "m3", "project": "quipu", "content": "SQLite requires _pragma=busy_timeout(5000)", "vector": [0.0, 0.0, 1.0]},
            {"id": "m4", "project": "other", "content": "Always run gofmt and go vet before commit", "vector": [1.0, 0.0, 0.0]},
        ]
        stats, peers = jr.find_near_duplicate_clusters(mems, cos_threshold=0.86)
        self.assertEqual(stats["cluster_count"], 1)
        self.assertEqual(stats["redundant_memories"], 1)
        self.assertEqual(stats["max_cluster_size"], 2)
        # m1's top peer in the same project should be m2 (not m4 from another project).
        self.assertEqual(peers["m1"][0][1]["id"], "m2")

    def test_stratified_sample_covers_small_projects(self):
        mems = [{"id": f"a{i}", "project": "big"} for i in range(95)] + [
            {"id": f"b{i}", "project": "small"} for i in range(5)
        ]
        sample = jr.stratified_sample(mems, 20, seed=44)
        self.assertEqual(len(sample), 20)
        projects = {m["project"] for m in sample}
        self.assertEqual(projects, {"big", "small"})

    def test_review_queue_load_and_compare_runs(self):
        with tempfile.TemporaryDirectory() as d1, tempfile.TemporaryDirectory() as d2:
            def write_run(d, sess_rows, mem_rows, judge_rows):
                for name, rows in (("sessions.jsonl", sess_rows), ("memories.jsonl", mem_rows), ("judged.jsonl", judge_rows)):
                    with open(os.path.join(d, name), "w", encoding="utf-8") as f:
                        for r in rows:
                            f.write(json.dumps(r) + "\n")

            sess1 = [
                {"session_key": "s1", "project": "quipu", "started_at": "2026-11-28T08:00:00Z", "messages": 10, "session_tokens": 5000, "created": 2, "pending_review": 0, "update_proposed": 1, "archive_proposed": 0},
                {"session_key": "s2", "project": "quipu", "started_at": "2026-11-29T08:00:00Z", "messages": 12, "session_tokens": 5000, "created": 1, "pending_review": 0, "update_proposed": 0, "archive_proposed": 0},
            ]
            mems1 = [
                {"id": "m1", "project": "quipu", "session_key": "s1", "content": "Fact one"},
                {"id": "m2", "project": "quipu", "session_key": "s2", "content": "Fact two"},
            ]
            judged1 = [
                {"id": "m1", "project": "quipu", "session_key": "s1", "label": "useful", "is_pitfall": False},
                {"id": "m2", "project": "quipu", "session_key": "s2", "label": "trivial", "is_pitfall": False},
            ]
            write_run(d1, sess1, mems1, judged1)

            sess2 = [
                {"session_key": "s1", "project": "quipu", "started_at": "2026-11-28T08:00:00Z", "messages": 10, "session_tokens": 5200, "created": 3, "pending_review": 0, "update_proposed": 0, "archive_proposed": 0},
                {"session_key": "s2", "project": "quipu", "started_at": "2026-11-29T08:00:00Z", "messages": 12, "session_tokens": 5100, "created": 1, "pending_review": 0, "update_proposed": 0, "archive_proposed": 0},
            ]
            mems2 = mems1 + [{"id": "m3", "project": "quipu", "session_key": "s1", "content": "Pitfall: SQLITE_BUSY"}]
            judged2 = judged1 + [{"id": "m3", "project": "quipu", "session_key": "s1", "label": "useful", "is_pitfall": True}]
            write_run(d2, sess2, mems2, judged2)

            m = jr.aggregate_metrics(d1)
            self.assertEqual(m["memories_per_10k_tokens"], 4.0)
            self.assertEqual(m["team_review_queue_load"]["active_days"], 2)
            self.assertEqual(m["team_review_queue_load"]["mean_per_active_day"], 2.0)

            comp = jr.compare_runs(d1, d2)
            self.assertEqual(comp["matched_sessions"], 2)
            self.assertEqual(comp["delta_useful_memories"], 1)
            self.assertEqual(comp["delta_useful_pitfall_memories"], 1)


if __name__ == "__main__":
    unittest.main()

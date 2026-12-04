#!/usr/bin/env python3
"""Score completed Route B author adjudication CSV against pre-committed criteria.

Run with:
  python3 -I evals/routeb/score.py <adjudication_filled.csv> [--summary <summary.json>] [--json-out <metrics.json>]
"""

from __future__ import annotations

import argparse
import csv
import json
import statistics
import sys
from collections import Counter, defaultdict
from pathlib import Path

# Baseline from evals/reports/real-session-extraction.md (#44 Stage 1).
JUDGE_USEFUL_STRATIFIED = 0.930  # 186 / 200
JUDGE_USEFUL_ALL_VALID = 0.926   # 226 / 244
REVIEW_QUEUE_RANGE = (38.6, 74.8)

ACCEPT_LABELS = {"接受", "小改后接受"}
WRONG_HARMFUL_LABEL = "错误或有害"

REJECT_REASONS = [
    "错误或有害",
    "太泛（模板化的废话）",
    "只适用于一时",
    "已有（CLAUDE.md 里已经写了）",
    "放错位置（比如应该是子目录规则）",
    "其他",
]


def load_csv(path: Path) -> list[dict[str, str]]:
    with path.open("r", encoding="utf-8-sig", newline="") as fh:
        return list(csv.DictReader(fh))


def _group_stats(rows: list[dict[str, str]]) -> dict:
    judged = [r for r in rows if (r.get("decision") or "").strip()]
    acc_exact = sum(1 for r in judged if r["decision"].strip() == "接受")
    acc_edit = sum(1 for r in judged if r["decision"].strip() == "小改后接受")
    rejected = sum(1 for r in judged if r["decision"].strip() == "拒绝")
    accepted = acc_exact + acc_edit
    n = len(judged)
    return {
        "total_rows": len(rows),
        "judged": n,
        "unjudged": len(rows) - n,
        "accepted_exact": acc_exact,
        "accepted_minor_edit": acc_edit,
        "accepted_total": accepted,
        "rejected": rejected,
        "accept_rate": round(accepted / n, 4) if n else None,
        "exact_accept_rate": round(acc_exact / n, 4) if n else None,
    }


def score(rows: list[dict[str, str]], summary: dict | None = None) -> dict:
    overall = _group_stats(rows)
    judged = [r for r in rows if (r.get("decision") or "").strip()]
    rejected_rows = [r for r in judged if r["decision"].strip() == "拒绝"]

    reason_counts = Counter()
    for r in rejected_rows:
        rs = (r.get("reject_reason") or "").strip() or "未填写原因"
        reason_counts[rs] += 1

    wrong_count = reason_counts.get(WRONG_HARMFUL_LABEL, 0)
    rej_n = len(rejected_rows)
    wrong_in_rejected = round(wrong_count / rej_n, 4) if rej_n else 0.0
    wrong_in_judged = round(wrong_count / len(judged), 4) if judged else 0.0

    by_repo_raw: dict[str, list[dict[str, str]]] = defaultdict(list)
    by_kind_raw: dict[str, list[dict[str, str]]] = defaultdict(list)
    by_date_raw: dict[str, list[dict[str, str]]] = defaultdict(list)
    by_overlap_raw: dict[str, list[dict[str, str]]] = defaultdict(list)
    for r in rows:
        by_repo_raw[r.get("repo", "")].append(r)
        by_kind_raw[r.get("kind", "")].append(r)
        by_date_raw[r.get("date", "")].append(r)
        by_overlap_raw[r.get("overlap_status", "")].append(r)

    # Verdict per pre-committed thresholds in task-1-route-b-prototype.md.
    acc_rate = overall["accept_rate"]
    if acc_rate is None:
        verdict = "待裁决"
        verdict_detail = "尚无已裁决样本。"
    elif acc_rate >= 0.60 and wrong_in_rejected <= 0.05:
        verdict = "路线 B 成立"
        verdict_detail = (
            f"接受率 {acc_rate*100:.1f}% ≥ 60%，且被拒绝行中「错误或有害」占比 "
            f"{wrong_in_rejected*100:.1f}% ≤ 5%。"
        )
    elif acc_rate >= 0.60 and wrong_in_rejected > 0.05:
        verdict = "有条件成立（错误/有害占比超线）"
        verdict_detail = (
            f"接受率 {acc_rate*100:.1f}% ≥ 60%，但被拒绝行中「错误或有害」占比 "
            f"{wrong_in_rejected*100:.1f}% > 5%。"
        )
    elif acc_rate >= 0.40:
        verdict = "有条件成立"
        top_reason = reason_counts.most_common(1)[0][0] if reason_counts else "未知"
        verdict_detail = (
            f"接受率 {acc_rate*100:.1f}% 落在 40%–60% 区间，主要拒绝原因为「{top_reason}」。"
        )
    else:
        verdict = "不成立"
        verdict_detail = f"接受率 {acc_rate*100:.1f}% < 40%。"

    # Daily PR line counts from summary.json (preferred) or inferred from CSV dates.
    pr_daily = {}
    if summary and summary.get("by_day"):
        entries = [int(d.get("pr_total_changed_entries", 0)) for d in summary["by_day"]]
        md_lines = [int(d.get("pr_added_markdown_lines", 0)) for d in summary["by_day"]]
        pr_daily = {
            "active_days": len(entries),
            "entries_per_day": entries,
            "mean_entries_per_day": round(statistics.mean(entries), 2) if entries else 0.0,
            "median_entries_per_day": round(statistics.median(entries), 2) if entries else 0.0,
            "max_entries_per_day": max(entries) if entries else 0,
            "mean_markdown_lines_per_day": round(statistics.mean(md_lines), 2) if md_lines else 0.0,
            "max_markdown_lines_per_day": max(md_lines) if md_lines else 0,
            "baseline_review_queue_range": list(REVIEW_QUEUE_RANGE),
        }
    else:
        day_counts = [len(v) for v in by_date_raw.values()]
        pr_daily = {
            "active_days": len(day_counts),
            "entries_per_day": day_counts,
            "mean_entries_per_day": round(statistics.mean(day_counts), 2) if day_counts else 0.0,
            "median_entries_per_day": round(statistics.median(day_counts), 2) if day_counts else 0.0,
            "max_entries_per_day": max(day_counts) if day_counts else 0,
            "baseline_review_queue_range": list(REVIEW_QUEUE_RANGE),
        }

    judge_gap = None
    if acc_rate is not None:
        judge_gap = {
            "author_accept_rate": acc_rate,
            "judge_useful_rate_stratified_200": JUDGE_USEFUL_STRATIFIED,
            "judge_useful_rate_all_244": JUDGE_USEFUL_ALL_VALID,
            "delta_vs_stratified_pts": round((acc_rate - JUDGE_USEFUL_STRATIFIED) * 100, 1),
            "delta_vs_all_valid_pts": round((acc_rate - JUDGE_USEFUL_ALL_VALID) * 100, 1),
        }

    reject_dist = {}
    for rs in REJECT_REASONS:
        c = reason_counts.get(rs, 0)
        reject_dist[rs] = {
            "count": c,
            "share_of_rejected": round(c / rej_n, 4) if rej_n else 0.0,
            "share_of_judged": round(c / len(judged), 4) if judged else 0.0,
        }
    for rs, c in reason_counts.items():
        if rs not in reject_dist:
            reject_dist[rs] = {
                "count": c,
                "share_of_rejected": round(c / rej_n, 4) if rej_n else 0.0,
                "share_of_judged": round(c / len(judged), 4) if judged else 0.0,
            }

    return {
        "overall": overall,
        "wrong_or_harmful": {
            "count": wrong_count,
            "share_of_rejected": wrong_in_rejected,
            "share_of_judged": wrong_in_judged,
        },
        "verdict": verdict,
        "verdict_detail": verdict_detail,
        "by_repo": {k: _group_stats(v) for k, v in sorted(by_repo_raw.items())},
        "by_kind": {k: _group_stats(v) for k, v in sorted(by_kind_raw.items())},
        "by_date": {k: _group_stats(v) for k, v in sorted(by_date_raw.items())},
        "by_overlap": {k: _group_stats(v) for k, v in sorted(by_overlap_raw.items())},
        "reject_reasons": reject_dist,
        "daily_pr": pr_daily,
        "vs_llm_judge": judge_gap,
    }


def format_markdown(res: dict) -> str:
    ov = res["overall"]
    acc_pct = f"{ov['accept_rate']*100:.1f}%" if ov["accept_rate"] is not None else "N/A"
    wh = res["wrong_or_harmful"]
    lines = [
        f"## 判定结论：{res['verdict']}",
        "",
        f"- {res['verdict_detail']}",
        f"- 已裁决：**{ov['judged']} / {ov['total_rows']}**（原样接受 {ov['accepted_exact']}，小改后接受 {ov['accepted_minor_edit']}，拒绝 {ov['rejected']}）",
        f"- 总体接受率：**{acc_pct}**；拒绝中「错误或有害」占比：**{wh['share_of_rejected']*100:.1f}%**（{wh['count']}/{ov['rejected']}）",
        "",
        "### 分记忆类型接受率",
        "",
        "| 类型 | 已裁决 | 原样接受 | 小改后接受 | 拒绝 | 接受率 |",
        "|---|---:|---:|---:|---:|---:|",
    ]
    for k, st in res["by_kind"].items():
        r = f"{st['accept_rate']*100:.1f}%" if st["accept_rate"] is not None else "-"
        lines.append(f"| `{k}` | {st['judged']} | {st['accepted_exact']} | {st['accepted_minor_edit']} | {st['rejected']} | {r} |")

    lines.extend([
        "",
        "### 拒绝原因分布",
        "",
        "| 拒绝原因 | 条数 | 占拒绝比例 | 占已裁决比例 |",
        "|---|---:|---:|---:|",
    ])
    for rs, d in res["reject_reasons"].items():
        if d["count"] == 0 and rs not in REJECT_REASONS:
            continue
        lines.append(f"| {rs} | {d['count']} | {d['share_of_rejected']*100:.1f}% | {d['share_of_judged']*100:.1f}% |")

    pr = res["daily_pr"]
    lines.extend([
        "",
        "### 每日 PR 变更负担 vs 审核队列基线",
        "",
        f"- 活跃天数：{pr['active_days']}",
        f"- 每日 PR 变更条数：平均 **{pr['mean_entries_per_day']}** / 中位 {pr['median_entries_per_day']} / 最大 **{pr['max_entries_per_day']}**",
        f"- 对照（#44 审核队列基线）：每个活跃日 **38.6–74.8** 条",
    ])
    if res["vs_llm_judge"]:
        jg = res["vs_llm_judge"]
        lines.extend([
            "",
            "### 与 #44 LLM Judge 有用率对比",
            "",
            f"- 作者逐行接受率：**{jg['author_accept_rate']*100:.1f}%**",
            f"- `real-session-extraction.md` LLM Judge 有用率：**93.0%**（200 条分层）/ **92.6%**（244 条全有效）",
            f"- 差值：**{jg['delta_vs_stratified_pts']:+.1f} 个百分点**（相对 93.0%）/ **{jg['delta_vs_all_valid_pts']:+.1f} 个百分点**（相对 92.6%）",
        ])
    return "\n".join(lines) + "\n"


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Score completed Route B adjudication CSV.")
    ap.add_argument("csv_path", type=Path, help="filled adjudication CSV path")
    ap.add_argument("--summary", type=Path, default=None, help="optional routeb-eval summary.json")
    ap.add_argument("--json-out", type=Path, default=None, help="optional JSON output path")
    args = ap.parse_args(argv)

    rows = load_csv(args.csv_path)
    summary = json.loads(args.summary.read_text(encoding="utf-8")) if args.summary and args.summary.exists() else None
    res = score(rows, summary=summary)
    if args.json_out:
        args.json_out.write_text(json.dumps(res, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(format_markdown(res))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

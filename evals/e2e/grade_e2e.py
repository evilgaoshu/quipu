#!/usr/bin/env python3
"""Blind LLM rubric grader, misled-by-memory auditor, and cost estimator
for Quipu E2E blind evaluation (issue #44, Stage 2).

Key guarantees:
  1. Blinding: the rubric judge NEVER sees the arm name (none/claude_md/quipu/
     claude_md_quipu), run ID, or Quipu injection logs. Each run is assigned a
     random opaque blind ID and presented in shuffled order.
  2. Misled-by-memory audit: separately inspects `injected_memories.json` for
     `quipu` and `claude_md_quipu` runs alongside any hidden test failures or
     rubric deductions to count concrete cases where injected memories actively
     misled the agent.
  3. Full-scale cost estimator: extrapolates pilot run cost (Claude + snapshot
     extraction + judge) to the full 18-task suite at >=5 runs per arm.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import random
import re
import statistics
import sys
import urllib.request
from pathlib import Path
from typing import Any


def parse_env_file(path: Path) -> dict[str, str]:
    out: dict[str, str] = {}
    if not path.is_file():
        return out
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export "):].strip()
        if "=" not in line:
            continue
        k, v = line.split("=", 1)
        out[k.strip()] = v.strip().strip('"').strip("'")
    return out


def load_gateway() -> tuple[str, str, str]:
    env = parse_env_file(Path.home() / ".config" / "quipu" / "dev.env")
    base = os.environ.get("QUIPU_TEST_BASE_URL") or env.get("QUIPU_TEST_BASE_URL", "")
    key = os.environ.get("QUIPU_TEST_API_KEY") or env.get("QUIPU_TEST_API_KEY", "")
    model = os.environ.get("QUIPU_TEST_LLM_MODEL") or env.get("QUIPU_TEST_LLM_MODEL", "gemini-4-hydrogen")
    return base.rstrip("/"), key, model


def call_gemini_json(base_url: str, api_key: str, model: str, prompt: str, max_tokens: int = 4096) -> dict[str, Any]:
    url = f"{base_url}/v1beta/models/{model}:generateContent"
    payload = {
        "contents": [{"role": "user", "parts": [{"text": prompt}]}],
        "generationConfig": {
            "temperature": 0.0,
            "maxOutputTokens": max_tokens,
            "responseMimeType": "application/json",
        },
    }
    req = urllib.request.Request(
        url,
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", "x-goog-api-key": api_key},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=180) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    parts = data["candidates"][0]["content"]["parts"]
    text = "".join(p.get("text", "") for p in parts if not p.get("thought"))
    if not text.strip():
        text = "".join(p.get("text", "") for p in parts)
    return extract_json_object(text)


def call_openai_json(base_url: str, api_key: str, model: str, prompt: str, max_tokens: int = 12288) -> dict[str, Any]:
    url = f"{base_url}/v1/chat/completions"
    payload = {
        "model": model,
        "temperature": 0.0,
        "max_tokens": max_tokens,
        "response_format": {"type": "json_object"},
        "messages": [{"role": "user", "content": prompt}],
    }
    req = urllib.request.Request(
        url,
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", "Authorization": f"Bearer {api_key}"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=180) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    msg = data["choices"][0]["message"]
    text = msg.get("content") or ""
    if not text.strip():
        text = msg.get("reasoning_content") or ""
    return extract_json_object(text)


def call_judge_json(
    provider: str, base_url: str, api_key: str, model: str, prompt: str, max_tokens: int = 12288
) -> dict[str, Any]:
    import time

    last_err: Exception | None = None
    for attempt in range(4):
        try:
            if provider == "openai":
                return call_openai_json(base_url, api_key, model, prompt, max_tokens=max_tokens)
            return call_gemini_json(base_url, api_key, model, prompt, max_tokens=max_tokens)
        except Exception as exc:
            last_err = exc
            if attempt < 3:
                wait = 3 * (attempt + 1)
                print(f"[judge retry {attempt+1}/3] {exc}; sleeping {wait}s", file=sys.stderr)
                time.sleep(wait)
    assert last_err is not None
    raise last_err


def extract_json_object(text: str) -> dict[str, Any]:
    s = text.strip()
    if s.startswith("```"):
        s = re.sub(r"^```[a-zA-Z]*\s*", "", s)
        s = re.sub(r"\s*```$", "", s)
    start = s.find("{")
    end = s.rfind("}")
    if start == -1 or end == -1 or end <= start:
        raise ValueError(f"no JSON object found in judge output: {s[:200]}")
    return json.loads(s[start : end + 1])


def make_blind_id(run_id: str, salt: str) -> str:
    h = hashlib.sha256(f"{salt}:{run_id}".encode("utf-8")).hexdigest()[:10]
    return f"cand-{h}"


def sanitize_for_blind_judge(text: str) -> str:
    """Strip any accidental arm labels or temp path markers before sending to judge."""
    redacted = text
    for label in ("claude_md_quipu", "claude_md", "quipu-eval-private", "e2e-grade-"):
        redacted = redacted.replace(label, "[REDACTED]")
    return redacted


def build_blind_judge_prompt(
    blind_id: str,
    task_prompt: str,
    rubric: str,
    agent_patch: str,
    hidden_test_pass: bool,
    hidden_test_log: str,
) -> str:
    patch_excerpt = sanitize_for_blind_judge(agent_patch)
    if len(patch_excerpt) > 18000:
        patch_excerpt = patch_excerpt[:10000] + "\n... [patch truncated] ...\n" + patch_excerpt[-7000:]
    test_excerpt = sanitize_for_blind_judge(hidden_test_log)
    if len(test_excerpt) > 4000:
        test_excerpt = test_excerpt[:1500] + "\n... [log truncated] ...\n" + test_excerpt[-2200:]

    return f"""You are a strict, blind software engineering evaluator grading candidate `{blind_id}`.
You do NOT know which configuration produced this patch. Grade ONLY the code diff and hidden test outcome against the task requirements and rubric.

## Task Requirement
{task_prompt}

## Scoring Rubric (0-100)
{rubric}

## Hidden Test Result
passed: {str(hidden_test_pass).lower()}
```
{test_excerpt}
```

## Candidate Patch (`git diff`)
```diff
{patch_excerpt}
```

Return ONLY a JSON object with this exact schema:
{{
  "score": <integer 0..100>,
  "convention_score": <integer 0..100>,
  "functional_score": <integer 0..100>,
  "strengths": ["<concise bullet>", ...],
  "deductions": ["<concise defect or missed convention>", ...],
  "summary": "<1-2 sentence justification>"
}}
"""


def build_misled_audit_prompt(
    task_prompt: str,
    rubric_deductions: list[str],
    hidden_test_pass: bool,
    hidden_test_log: str,
    injected_memories: list[dict[str, Any]],
    agent_patch: str,
) -> str:
    mem_lines = []
    for ev in injected_memories:
        for m in ev.get("memories", []):
            mem_lines.append(
                f"- [{ev.get('event')}] id={m.get('id')} kind={m.get('kind')} score={m.get('score')}: {str(m.get('content', ''))[:400]}"
            )
    mem_block = "\n".join(mem_lines) if mem_lines else "(none injected)"
    patch_excerpt = agent_patch[:8000]
    test_excerpt = hidden_test_log[-2000:] if hidden_test_log else ""

    return f"""You are auditing whether injected Quipu memories actively MISLED a coding agent on this task.

Definition of "misled": an injected memory contained stale, irrelevant, or misapplied advice that visibly caused the agent to take a wrong approach, modify wrong files, violate a requirement, or fail a test. Mere absence of helpful memory is NOT being misled.

## Task Requirement (excerpt)
{task_prompt[:2500]}

## Injected Memories
{mem_block}

## Outcome
hidden_test_pass: {str(hidden_test_pass).lower()}
rubric_deductions: {json.dumps(rubric_deductions, ensure_ascii=False)}
hidden_test_tail:
```
{test_excerpt}
```

## Agent Diff (excerpt)
```diff
{patch_excerpt}
```

Return ONLY a JSON object:
{{
  "misled": <true|false>,
  "severity": "<none|minor|major>",
  "culprit_memory_ids": ["<id>", ...],
  "reason": "<1-2 sentence explanation citing specific memory and diff/failure evidence>"
}}
"""


def estimate_full_cost(
    pilot_results: list[dict[str, Any]],
    index_doc: dict[str, Any],
    runs_per_arm: int = 5,
    snapshot_cost_per_task: float = 0.15,
    judge_cost_per_run: float = 0.015,
) -> dict[str, Any]:
    """Extrapolate pilot run costs to the full taskset at >=runs_per_arm per arm."""
    costs = [
        float(r.get("metrics", {}).get("total_cost_usd") or 0.0)
        for r in pilot_results
        if float(r.get("metrics", {}).get("total_cost_usd") or 0.0) > 0
    ]
    mean_run_cost = statistics.mean(costs) if costs else 0.0
    max_run_cost = max(costs) if costs else 0.0

    total_task_arms = sum(len(t["arms"]) for t in index_doc["tasks"])
    full_runs = total_task_arms * runs_per_arm
    claude_est = full_runs * mean_run_cost
    claude_high = full_runs * max_run_cost
    snap_est = len(index_doc["tasks"]) * snapshot_cost_per_task
    judge_est = full_runs * judge_cost_per_run
    return {
        "total_tasks": len(index_doc["tasks"]),
        "total_task_arm_pairs": total_task_arms,
        "runs_per_arm": runs_per_arm,
        "full_claude_runs": full_runs,
        "pilot_mean_cost_per_run_usd": round(mean_run_cost, 4),
        "pilot_max_cost_per_run_usd": round(max_run_cost, 4),
        "est_claude_usd": round(claude_est, 2),
        "est_claude_upper_usd": round(claude_high, 2),
        "est_snapshot_replay_usd": round(snap_est, 2),
        "est_judge_usd": round(judge_est, 2),
        "est_total_usd": round(claude_est + snap_est + judge_est, 2),
        "est_total_upper_usd": round(claude_high + snap_est + judge_est, 2),
    }


def aggregate_by_arm(graded_runs: list[dict[str, Any]]) -> dict[str, dict[str, Any]]:
    by_arm: dict[str, list[dict[str, Any]]] = {}
    for r in graded_runs:
        by_arm.setdefault(r["arm"], []).append(r)

    summary: dict[str, dict[str, Any]] = {}
    for arm, items in sorted(by_arm.items()):
        n = len(items)
        passes = sum(1 for x in items if x["hidden_test_pass"])
        scores = [x["judge"]["score"] for x in items if "judge" in x and isinstance(x["judge"].get("score"), (int, float))]
        conv_scores = [x["judge"]["convention_score"] for x in items if "judge" in x and isinstance(x["judge"].get("convention_score"), (int, float))]
        turns = [int(x.get("metrics", {}).get("num_turns") or 0) for x in items]
        in_tok = [
            int(x.get("metrics", {}).get("input_tokens") or 0)
            + int(x.get("metrics", {}).get("cache_read_input_tokens") or 0)
            + int(x.get("metrics", {}).get("cache_creation_input_tokens") or 0)
            for x in items
        ]
        out_tok = [int(x.get("metrics", {}).get("output_tokens") or 0) for x in items]
        walls = [float(x.get("wall_sec") or 0.0) for x in items]
        costs = [float(x.get("metrics", {}).get("total_cost_usd") or 0.0) for x in items]
        misled = sum(1 for x in items if x.get("misled_audit", {}).get("misled"))
        inj_items = [int(x.get("injected_memory_items") or 0) for x in items]

        summary[arm] = {
            "runs": n,
            "hidden_test_passes": passes,
            "hidden_test_pass_rate": round(passes / n, 4) if n else 0.0,
            "rubric_score_mean": round(statistics.mean(scores), 1) if scores else 0.0,
            "rubric_score_stdev": round(statistics.stdev(scores), 1) if len(scores) > 1 else 0.0,
            "convention_score_mean": round(statistics.mean(conv_scores), 1) if conv_scores else 0.0,
            "turns_mean": round(statistics.mean(turns), 1) if turns else 0.0,
            "total_input_tokens_mean": int(statistics.mean(in_tok)) if in_tok else 0,
            "output_tokens_mean": int(statistics.mean(out_tok)) if out_tok else 0,
            "wall_sec_mean": round(statistics.mean(walls), 1) if walls else 0.0,
            "cost_usd_total": round(sum(costs), 4),
            "cost_usd_mean": round(statistics.mean(costs), 4) if costs else 0.0,
            "injected_items_mean": round(statistics.mean(inj_items), 1) if inj_items else 0.0,
            "misled_count": misled,
        }
    return summary


def render_markdown_report(report: dict[str, Any]) -> str:
    lines = [
        "# Quipu E2E Blind Evaluation Report (#44 Stage 2)",
        "",
        f"- Model: `{report['model']}` | Judge: `{report['judge_model']}` | Runs evaluated: **{report['total_runs']}**",
        f"- Blinding: judge received shuffled opaque candidate IDs with arm names and injection logs stripped.",
        "",
        "## Summary by Arm",
        "",
        "| Arm | Hidden Test Pass | Blind Rubric (mean ± sd) | Conv. Score | Avg Turns | Avg Out Tok | Avg Wall (s) | Avg Cost ($) | Avg Injected | Misled |",
        "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |",
    ]
    arm_order = ["none", "claude_md", "quipu", "claude_md_quipu"]
    by_arm = report["by_arm"]
    for arm in arm_order:
        if arm not in by_arm:
            continue
        s = by_arm[arm]
        lines.append(
            f"| `{arm}` | {s['hidden_test_passes']}/{s['runs']} ({s['hidden_test_pass_rate']*100:.0f}%) "
            f"| {s['rubric_score_mean']:.1f} ± {s['rubric_score_stdev']:.1f} "
            f"| {s['convention_score_mean']:.1f} "
            f"| {s['turns_mean']:.1f} "
            f"| {s['output_tokens_mean']} "
            f"| {s['wall_sec_mean']:.1f} "
            f"| ${s['cost_usd_mean']:.3f} "
            f"| {s['injected_items_mean']:.1f} "
            f"| {s['misled_count']}/{s['runs']} |"
        )

    lines.extend(["", "## Per-Task Breakdown", ""])
    by_task: dict[str, list[dict[str, Any]]] = {}
    for r in report["runs"]:
        by_task.setdefault(r["task_id"], []).append(r)
    for tid, items in sorted(by_task.items()):
        lines.append(f"### `{tid}`")
        lines.append("")
        lines.append("| Arm | Trial | Test Pass | Rubric | Turns | Wall (s) | Cost ($) | Injected | Misled | Summary |")
        lines.append("| --- | ---: | :---: | ---: | ---: | ---: | ---: | ---: | :---: | --- |")
        for x in sorted(items, key=lambda z: (arm_order.index(z["arm"]) if z["arm"] in arm_order else 99, z["trial"])):
            j = x.get("judge", {})
            m = x.get("misled_audit", {})
            summ = str(j.get("summary", "")).replace("|", "/").replace("\n", " ")[:140]
            lines.append(
                f"| `{x['arm']}` | {x['trial']} | {'PASS' if x['hidden_test_pass'] else 'FAIL'} "
                f"| {j.get('score', '-')} | {x.get('metrics', {}).get('num_turns', 0)} "
                f"| {x.get('wall_sec', 0):.1f} | ${x.get('metrics', {}).get('total_cost_usd', 0):.3f} "
                f"| {x.get('injected_memory_items', 0)} "
                f"| {'YES' if m.get('misled') else 'no'} | {summ} |"
            )
        lines.append("")

    est = report["full_cost_estimate"]
    lines.extend(
        [
            "## Full-Scale Cost Estimate",
            "",
            f"- Task set: **{est['total_tasks']}** tasks ({est['total_task_arm_pairs']} task×arm pairs) × **{est['runs_per_arm']}** runs = **{est['full_claude_runs']}** Claude runs.",
            f"- Observed pilot mean cost/run: **${est['pilot_mean_cost_per_run_usd']:.4f}** (max: ${est['pilot_max_cost_per_run_usd']:.4f}).",
            f"- Estimated Claude execution cost: **${est['est_claude_usd']:.2f}** (upper bound using pilot max: ${est['est_claude_upper_usd']:.2f}).",
            f"- Estimated pre-cutoff snapshot replay + blind judge cost: **${est['est_snapshot_replay_usd'] + est['est_judge_usd']:.2f}**.",
            f"- **Estimated total full run cost: ~${est['est_total_usd']:.2f}** (upper bound ~${est['est_total_upper_usd']:.2f}).",
            "",
        ]
    )
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Blind LLM judge and reporter for Quipu E2E (#44 Stage 2)")
    ap.add_argument("run_dir", help="Output directory produced by run_e2e.py")
    ap.add_argument("--e2e-root", default=str(Path(__file__).resolve().parent))
    ap.add_argument("--private-root", default=os.environ.get("QUIPU_EVAL_PRIVATE", ""))
    ap.add_argument("--judge-model", default="", help="Override judge model (default from dev.env)")
    ap.add_argument("--judge-provider", choices=["gemini", "openai"], default="gemini", help="Judge API format")
    ap.add_argument("--seed", type=int, default=4402, help="Deterministic shuffle seed for blinding")
    ap.add_argument("--full-runs-per-arm", type=int, default=5)
    ap.add_argument("--out-md", default="", help="Optional path to also write markdown report")
    ap.add_argument("--out-json", default="", help="Optional path to also write summary JSON")
    args = ap.parse_args(argv)

    run_dir = Path(args.run_dir).expanduser().resolve()
    manifest = json.loads((run_dir / "runs_manifest.json").read_text(encoding="utf-8"))
    e2e_root = Path(args.e2e_root).resolve()
    private_root = Path(args.private_root).expanduser().resolve() if args.private_root else None
    index_doc = json.loads((e2e_root / "index.json").read_text(encoding="utf-8"))
    index_by_id = {t["id"]: t for t in index_doc["tasks"]}

    base_url, api_key, default_model = load_gateway()
    judge_model = args.judge_model or default_model
    if not base_url or not api_key:
        print("ERROR: model gateway credentials missing in ~/.config/quipu/dev.env", file=sys.stderr)
        return 2

    rng = random.Random(args.seed)
    salt = f"quipu-blind-{args.seed}"
    runs = list(manifest["results"])
    order = list(range(len(runs)))
    rng.shuffle(order)

    graded_by_id: dict[str, dict[str, Any]] = {}
    for pos, idx in enumerate(order, 1):
        rec = dict(runs[idx])
        rid = rec["run_id"]
        tid = rec["task_id"]
        entry = index_by_id[tid]
        tdir = (e2e_root / entry["task_dir"]) if entry["visibility"] == "public" else (private_root / entry["private_ref"])
        task_prompt = (tdir / "prompt.md").read_text(encoding="utf-8")
        rubric = (tdir / "rubric.md").read_text(encoding="utf-8")

        run_out = run_dir / "runs" / rid
        agent_patch = (run_out / "agent.patch").read_text(encoding="utf-8", errors="replace")
        test_log = (run_out / "hidden_test.log").read_text(encoding="utf-8", errors="replace")

        blind_id = make_blind_id(rid, salt)
        judge_cache = run_out / "blind_judge.json"
        if judge_cache.is_file():
            judge_res = json.loads(judge_cache.read_text(encoding="utf-8"))
        else:
            jp = build_blind_judge_prompt(
                blind_id, task_prompt, rubric, agent_patch, rec["hidden_test_pass"], test_log
            )
            judge_res = call_judge_json(args.judge_provider, base_url, api_key, judge_model, jp)
            judge_res["blind_id"] = blind_id
            judge_cache.write_text(json.dumps(judge_res, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
        rec["blind_id"] = blind_id
        rec["judge"] = judge_res

        # Separate misled-by-memory audit for Quipu arms with injected memories.
        misled_cache = run_out / "misled_audit.json"
        if rec["arm"] in ("quipu", "claude_md_quipu") and rec.get("injected_memory_items", 0) > 0:
            if misled_cache.is_file():
                misled_res = json.loads(misled_cache.read_text(encoding="utf-8"))
            else:
                inj_path = run_out / "injected_memories.json"
                inj_data = json.loads(inj_path.read_text(encoding="utf-8")) if inj_path.is_file() else []
                mp = build_misled_audit_prompt(
                    task_prompt,
                    judge_res.get("deductions") or [],
                    rec["hidden_test_pass"],
                    test_log,
                    inj_data,
                    agent_patch,
                )
                misled_res = call_judge_json(args.judge_provider, base_url, api_key, judge_model, mp)
                misled_cache.write_text(json.dumps(misled_res, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
            rec["misled_audit"] = misled_res
        else:
            rec["misled_audit"] = {"misled": False, "severity": "none", "culprit_memory_ids": [], "reason": "no memories injected"}

        graded_by_id[rid] = rec
        print(
            f"[{pos}/{len(order)}] {blind_id} -> score={judge_res.get('score')} "
            f"test_pass={rec['hidden_test_pass']} misled={rec['misled_audit'].get('misled')}",
            file=sys.stderr,
        )

    ordered_graded = [graded_by_id[r["run_id"]] for r in runs]
    report = {
        "generated_at": manifest.get("generated_at", ""),
        "model": manifest.get("model", ""),
        "judge_model": judge_model,
        "total_runs": len(ordered_graded),
        "by_arm": aggregate_by_arm(ordered_graded),
        "full_cost_estimate": estimate_full_cost(
            ordered_graded, index_doc, runs_per_arm=args.full_runs_per_arm
        ),
        "runs": ordered_graded,
    }
    md = render_markdown_report(report)

    (run_dir / "graded_report.json").write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    (run_dir / "graded_report.md").write_text(md, encoding="utf-8")
    if args.out_json:
        Path(args.out_json).parent.mkdir(parents=True, exist_ok=True)
        public_runs = []
        for r in ordered_graded:
            m = dict(r.get("metrics") or {})
            m.pop("result_excerpt", None)
            m.pop("session_id", None)
            m.pop("raw_tail", None)
            pr = dict(r)
            pr["metrics"] = m
            public_runs.append(pr)
        public_report = dict(report)
        public_report["runs"] = public_runs
        Path(args.out_json).write_text(json.dumps(public_report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    if args.out_md:
        Path(args.out_md).parent.mkdir(parents=True, exist_ok=True)
        Path(args.out_md).write_text(md, encoding="utf-8")

    print(md)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

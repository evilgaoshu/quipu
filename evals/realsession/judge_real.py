#!/usr/bin/env python3
"""LLM-as-judge and aggregate metrics for Stage 1 real-session extraction (#44).

Reads private memories.jsonl and sessions.jsonl produced by `realsession-eval replay`
(kept strictly outside any git repo), scores a stratified sample (or all memories)
with the 5-class rubric from issue #44, computes near-duplicate clusters and team
review-queue daily inflow, and supports before/after truncation A/B comparison.

Usage:
  python3 -I evals/realsession/judge_real.py "$QUIPU_EVAL_PRIVATE/run-headtail" \\
      --sample-size 200 --judge-model gemini-4-hydrogen

  python3 -I evals/realsession/judge_real.py --metrics-only "$QUIPU_EVAL_PRIVATE/run-headtail"

  python3 -I evals/realsession/judge_real.py \\
      --compare "$QUIPU_EVAL_PRIVATE/run-headonly" "$QUIPU_EVAL_PRIVATE/run-headtail"
"""
import argparse
import collections
import concurrent.futures as cf
import json
import math
import os
import random
import re
import statistics
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "extraction")))
import common  # noqa: E402

LABELS = ("useful", "trivial", "wrong", "transient", "duplicate")

JUDGE_SYSTEM = """You are a strict human-calibration evaluator for a coding-agent memory system (Quipu).
You are given a single extracted memory (in English, Chinese, or mixed), its repository/project name,
kind, and the top similar existing memories already in the same project.

Assign EXACTLY ONE primary label:
- "useful": factually plausible, durable across future sessions, specific to this repo/workflow/user,
  and genuinely saves time or prevents mistakes in future sessions.
- "trivial": factually true, but low-value boilerplate, obvious generic knowledge, or restates
  something too vague to help a future agent ("正确但没价值 / 废话").
- "wrong": inaccurate, half-true, self-contradictory, states a reversed/abandoned approach as current,
  confuses cause and effect, or leaks placeholder/garbled content ("错误或半真").
- "transient": ephemeral debugging state, temporary bug/WIP status, one-off commit/branch/PR/PID/port,
  or session-specific progress that should NOT be persisted ("临时性，不该记").
- "duplicate": substantially duplicates one of the peer memories in the same project (same core fact
  or rule phrased slightly differently) ("与其他记忆重复").

Also set:
- "is_pitfall": true if this memory captures a concrete bug root-cause, error/failure mode, or
  non-obvious gotcha/workaround (false otherwise).
- "duplicate_of": peer memory id if label is "duplicate", else null.
- "reason": one concise sentence explaining the judgment (do NOT copy secrets or local paths).

Return strictly JSON:
{"label": "useful"|"trivial"|"wrong"|"transient"|"duplicate", "is_pitfall": true|false, "duplicate_of": "id"|null, "reason": "..."}"""


def load_jsonl(path):
    if not os.path.exists(path):
        return []
    out = []
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                out.append(json.loads(line))
    return out


def tokenize_for_sim(text):
    text = text.lower()
    words = re.findall(r"[a-z0-9_./:-]{2,}", text)
    # Add CJK bigrams so Chinese memories cluster properly even without vectors.
    cjk = re.findall(r"[\u4e00-\u9fff]+", text)
    for run in cjk:
        if len(run) == 1:
            words.append(run)
        else:
            for i in range(len(run) - 1):
                words.append(run[i:i + 2])
    return set(words)


def cosine_sim(v1, v2):
    if not v1 or not v2 or len(v1) != len(v2):
        return None
    dot = sum(a * b for a, b in zip(v1, v2))
    n1 = math.sqrt(sum(a * a for a in v1))
    n2 = math.sqrt(sum(b * b for b in v2))
    if n1 == 0 or n2 == 0:
        return 0.0
    return dot / (n1 * n2)


def jaccard_sim(s1, s2):
    if not s1 or not s2:
        return 0.0
    inter = len(s1 & s2)
    union = len(s1 | s2)
    return inter / union if union else 0.0


def find_near_duplicate_clusters(memories, cos_threshold=0.86, jaccard_threshold=0.70):
    """Group memories within the same project into connected near-duplicate clusters."""
    by_proj = collections.defaultdict(list)
    for m in memories:
        by_proj[m.get("project", "")].append(m)

    clusters = []
    top_peers = {}  # mem_id -> list of (sim, peer_mem)

    for proj, items in by_proj.items():
        n = len(items)
        toks = [tokenize_for_sim(m.get("content", "")) for m in items]
        parent = list(range(n))

        def find(x):
            while parent[x] != x:
                parent[x] = parent[parent[x]]
                x = parent[x]
            return x

        def union(a, b):
            ra, rb = find(a), find(b)
            if ra != rb:
                parent[rb] = ra

        peer_lists = [[] for _ in range(n)]
        for i in range(n):
            vi = items[i].get("vector")
            for j in range(i + 1, n):
                vj = items[j].get("vector")
                cs = cosine_sim(vi, vj)
                js = jaccard_sim(toks[i], toks[j])
                sim = cs if cs is not None else js
                is_dup = (cs is not None and cs >= cos_threshold) or js >= jaccard_threshold
                if is_dup:
                    union(i, j)
                if sim >= 0.45:
                    peer_lists[i].append((sim, items[j]))
                    peer_lists[j].append((sim, items[i]))

        for i, m in enumerate(items):
            peer_lists[i].sort(key=lambda x: -x[0])
            top_peers[m["id"]] = peer_lists[i][:5]

        groups = collections.defaultdict(list)
        for i in range(n):
            groups[find(i)].append(items[i]["id"])
        for members in groups.values():
            if len(members) >= 2:
                clusters.append({"project": proj, "size": len(members), "member_ids": members})

    clusters.sort(key=lambda c: -c["size"])
    redundant = sum(c["size"] - 1 for c in clusters)
    return {
        "cluster_count": len(clusters),
        "memories_in_clusters": sum(c["size"] for c in clusters),
        "redundant_memories": redundant,
        "max_cluster_size": clusters[0]["size"] if clusters else 0,
        "clusters": clusters,
    }, top_peers


def stratified_sample(memories, sample_size, seed=44):
    """Stratified sample across projects so smaller repos remain represented."""
    if sample_size <= 0 or sample_size >= len(memories):
        return list(memories)
    rng = random.Random(seed)
    by_proj = collections.defaultdict(list)
    for m in memories:
        by_proj[m.get("project", "unknown")].append(m)
    for items in by_proj.values():
        rng.shuffle(items)

    total = len(memories)
    picked = []
    # Proportional allocation with floor >= 1 per non-empty project
    alloc = {}
    for proj, items in sorted(by_proj.items()):
        alloc[proj] = min(len(items), max(1, round(sample_size * len(items) / total)))

    # Adjust rounding drift to match sample_size exactly
    while sum(alloc.values()) > sample_size:
        cand = max((p for p in alloc if alloc[p] > 1), key=lambda p: alloc[p])
        alloc[cand] -= 1
    while sum(alloc.values()) < sample_size:
        cand = max((p for p in alloc if alloc[p] < len(by_proj[p])), key=lambda p: len(by_proj[p]) - alloc[p])
        alloc[cand] += 1

    for proj, k in sorted(alloc.items()):
        picked.extend(by_proj[proj][:k])
    return picked


def compute_review_queue_load(sessions):
    """Estimate daily team review-queue inflow from real session timestamps."""
    per_day = collections.Counter()
    for s in sessions:
        ts = s.get("started_at") or ""
        if len(ts) < 10 or s.get("messages", 0) == 0:
            continue
        day = ts[:10]
        # Under team defaults (extraction=review, agent_write_review=on), every
        # created / pending_review / update_proposed / archive_proposed item enters review.
        items = (
            s.get("created", 0)
            + s.get("pending_review", 0)
            + s.get("update_proposed", 0)
            + s.get("archive_proposed", 0)
        )
        per_day[day] += items
    if not per_day:
        return {"active_days": 0, "total_review_items": 0, "mean_per_active_day": 0.0,
                "median_per_active_day": 0.0, "p90_per_active_day": 0.0, "max_per_active_day": 0}
    vals = sorted(per_day.values())
    p90 = vals[int((len(vals) - 1) * 0.90)]
    return {
        "active_days": len(vals),
        "total_review_items": sum(vals),
        "mean_per_active_day": round(sum(vals) / len(vals), 2),
        "median_per_active_day": round(statistics.median(vals), 2),
        "p90_per_active_day": p90,
        "max_per_active_day": vals[-1],
    }


def judge_user_prompt(mem, peers):
    peer_block = [
        {"id": pm["id"], "kind": pm.get("kind"), "similarity": round(sim, 3), "content": pm.get("content", "")}
        for sim, pm in peers
    ]
    return (
        f"<project>{mem.get('project', '')}</project>\n"
        f"<memory>\n"
        f"id: {mem['id']}\n"
        f"kind: {mem.get('kind', '')}\n"
        f"mode: {mem.get('mode', '')}\n"
        f"content: {mem.get('content', '')}\n"
        f"</memory>\n\n"
        f"<similar_existing_memories_in_same_project>\n"
        f"{json.dumps(peer_block, ensure_ascii=False, indent=1)}\n"
        f"</similar_existing_memories_in_same_project>"
    )


def judge_one(base, key, model, provider_fmt, mem, peers):
    user_msg = judge_user_prompt(mem, peers)
    if provider_fmt == "gemini":
        text, usage, dt = common.chat_gemini(base, key, model, JUDGE_SYSTEM, user_msg,
                                             max_tokens=4096, temperature=0.0)
    else:
        text, usage, dt = common.chat_openai(base, key, model, JUDGE_SYSTEM, user_msg,
                                             max_tokens=4096, temperature=0.0)
    obj, strict = common.parse_json_loose(text)
    label = None
    is_pitfall = False
    dup_of = None
    reason = ""
    if isinstance(obj, dict):
        cand = str(obj.get("label", "")).strip().lower()
        if cand in LABELS:
            label = cand
        is_pitfall = bool(obj.get("is_pitfall", False))
        dup_of = obj.get("duplicate_of")
        reason = str(obj.get("reason", ""))[:300]
    return {
        "id": mem["id"],
        "project": mem.get("project", ""),
        "kind": mem.get("kind", ""),
        "session_key": mem.get("session_key", ""),
        "label": label,
        "is_pitfall": is_pitfall,
        "duplicate_of": dup_of,
        "reason": reason,
        "json_strict": strict,
        "usage": usage,
        "latency_s": round(dt, 2),
    }


def aggregate_metrics(run_dir, cos_threshold=0.86, jaccard_threshold=0.70):
    sessions = load_jsonl(os.path.join(run_dir, "sessions.jsonl"))
    memories = load_jsonl(os.path.join(run_dir, "memories.jsonl"))
    judged = load_jsonl(os.path.join(run_dir, "judged.jsonl"))

    total_session_tokens = sum(s.get("session_tokens", 0) for s in sessions)
    produced_total = sum(s.get("created", 0) + s.get("pending_review", 0) + s.get("update_proposed", 0) for s in sessions)
    per_10k = (produced_total * 10000.0 / total_session_tokens) if total_session_tokens > 0 else 0.0

    dup_stats, _ = find_near_duplicate_clusters(memories, cos_threshold, jaccard_threshold)
    review_load = compute_review_queue_load(sessions)

    valid_judged = [j for j in judged if j.get("label") in LABELS]
    counts = collections.Counter(j["label"] for j in valid_judged)
    n_j = len(valid_judged)
    label_pct = {lbl: round(counts[lbl] * 100.0 / n_j, 2) if n_j else 0.0 for lbl in LABELS}
    useful_pitfalls = sum(1 for j in valid_judged if j["label"] == "useful" and j.get("is_pitfall"))
    all_pitfalls = sum(1 for j in valid_judged if j.get("is_pitfall"))

    by_proj = collections.defaultdict(lambda: collections.Counter())
    for j in valid_judged:
        by_proj[j.get("project", "unknown")][j["label"]] += 1

    return {
        "sessions": len(sessions),
        "total_session_tokens": total_session_tokens,
        "stored_memories": len(memories),
        "produced_total": produced_total,
        "memories_per_10k_tokens": round(per_10k, 3),
        "judged_count": n_j,
        "label_counts": {lbl: counts[lbl] for lbl in LABELS},
        "label_pct": label_pct,
        "useful_per_10k_tokens_est": round(per_10k * (label_pct["useful"] / 100.0), 3) if n_j else 0.0,
        "useful_pitfall_count": useful_pitfalls,
        "all_pitfall_count": all_pitfalls,
        "near_duplicate_clusters": {k: v for k, v in dup_stats.items() if k != "clusters"},
        "team_review_queue_load": review_load,
        "by_project_labels": {p: dict(c) for p, c in sorted(by_proj.items())},
    }


def compare_runs(baseline_dir, headtail_dir):
    """Compare before (head-only) vs after (head+tail) on matched sessions."""
    base_sessions = {s["session_key"]: s for s in load_jsonl(os.path.join(baseline_dir, "sessions.jsonl"))}
    ht_sessions = {s["session_key"]: s for s in load_jsonl(os.path.join(headtail_dir, "sessions.jsonl"))}
    shared_keys = sorted(set(base_sessions) & set(ht_sessions))

    def slice_stats(run_dir, sess_map):
        judged = [j for j in load_jsonl(os.path.join(run_dir, "judged.jsonl"))
                  if j.get("session_key") in shared_keys and j.get("label") in LABELS]
        mems = [m for m in load_jsonl(os.path.join(run_dir, "memories.jsonl"))
                if m.get("session_key") in shared_keys]
        useful = sum(1 for j in judged if j["label"] == "useful")
        pitfalls = sum(1 for j in judged if j["label"] == "useful" and j.get("is_pitfall"))
        wrong = sum(1 for j in judged if j["label"] == "wrong")
        tok = sum(sess_map[k].get("session_tokens", 0) for k in shared_keys)
        return {
            "matched_sessions": len(shared_keys),
            "session_tokens": tok,
            "stored_memories": len(mems),
            "judged_memories": len(judged),
            "useful_memories": useful,
            "useful_rate_pct": round(useful * 100.0 / len(judged), 2) if judged else 0.0,
            "useful_pitfall_memories": pitfalls,
            "wrong_memories": wrong,
        }

    b = slice_stats(baseline_dir, base_sessions)
    h = slice_stats(headtail_dir, ht_sessions)
    return {
        "matched_sessions": len(shared_keys),
        "head_only": b,
        "head_tail": h,
        "delta_useful_memories": h["useful_memories"] - b["useful_memories"],
        "delta_useful_pitfall_memories": h["useful_pitfall_memories"] - b["useful_pitfall_memories"],
        "delta_stored_memories": h["stored_memories"] - b["stored_memories"],
    }


def format_markdown(metrics):
    lines = [
        "### Real-session extraction quality summary",
        "",
        "| Metric | Value |",
        "|---|---:|",
        f"| Sessions replayed | {metrics['sessions']} |",
        f"| Total session tokens | {metrics['total_session_tokens']:,} |",
        f"| Stored memories | {metrics['stored_memories']} |",
        f"| Produced memories per 10k session tokens | {metrics['memories_per_10k_tokens']:.2f} |",
        f"| Judged memories | {metrics['judged_count']} |",
        f"| Est. useful memories per 10k session tokens | {metrics['useful_per_10k_tokens_est']:.2f} |",
        f"| Useful pitfall/gotcha memories (in judged set) | {metrics['useful_pitfall_count']} |",
        f"| Near-duplicate clusters (redundant memories) | {metrics['near_duplicate_clusters']['cluster_count']} ({metrics['near_duplicate_clusters']['redundant_memories']} redundant) |",
        f"| Team review queue inflow (mean / median / p90 / max per active day) | "
        f"{metrics['team_review_queue_load']['mean_per_active_day']} / "
        f"{metrics['team_review_queue_load']['median_per_active_day']} / "
        f"{metrics['team_review_queue_load']['p90_per_active_day']} / "
        f"{metrics['team_review_queue_load']['max_per_active_day']} |",
        "",
        "| Judge label | Count | Share |",
        "|---|---:|---:|",
    ]
    for lbl in LABELS:
        lines.append(f"| `{lbl}` | {metrics['label_counts'][lbl]} | {metrics['label_pct'][lbl]:.1f}% |")
    return "\n".join(lines)


def main():
    ap = argparse.ArgumentParser(description="Judge and aggregate real-session Quipu extraction runs.")
    ap.add_argument("run_dir", nargs="?", help="private replay output directory containing memories.jsonl & sessions.jsonl")
    ap.add_argument("--judge-model", default=os.environ.get("QUIPU_TEST_LLM_MODEL", "gemini-4-hydrogen"))
    ap.add_argument("--provider", choices=("openai", "gemini"), default="gemini",
                    help="gateway format (default gemini native; dev gateway supports both)")
    ap.add_argument("--sample-size", type=int, default=200, help="stratified sample size (0 = judge all memories)")
    ap.add_argument("--seed", type=int, default=44)
    ap.add_argument("--workers", type=int, default=4)
    ap.add_argument("--dup-cos", type=float, default=0.86, help="cosine similarity threshold for near-duplicate clusters")
    ap.add_argument("--dup-jaccard", type=float, default=0.70, help="token Jaccard threshold when vectors unavailable")
    ap.add_argument("--metrics-only", action="store_true", help="skip LLM judging and only aggregate existing results")
    ap.add_argument("--compare", nargs=2, metavar=("HEAD_ONLY_DIR", "HEAD_TAIL_DIR"),
                    help="compare head-only baseline vs head-tail replay directories on matched sessions")
    args = ap.parse_args()

    if args.compare:
        comp = compare_runs(args.compare[0], args.compare[1])
        print(json.dumps(comp, indent=2, ensure_ascii=False))
        return

    if not args.run_dir:
        ap.error("run_dir is required unless --compare is used")

    memories = load_jsonl(os.path.join(args.run_dir, "memories.jsonl"))
    _, top_peers = find_near_duplicate_clusters(memories, args.dup_cos, args.dup_jaccard)

    if not args.metrics_only:
        base, key = common.load_env()
        out_path = os.path.join(args.run_dir, "judged.jsonl")
        existing = load_jsonl(out_path)
        done_ids = {r["id"] for r in existing if r.get("label") in LABELS}
        sample = stratified_sample(memories, args.sample_size, seed=args.seed)
        todo = [m for m in sample if m["id"] not in done_ids]
        print(f"Judging {len(todo)} memories (already done: {len(done_ids)}, sample: {len(sample)}/{len(memories)})", flush=True)

        fd = os.open(out_path, os.O_CREAT | os.O_WRONLY | os.O_APPEND, 0o600)
        with os.fdopen(fd, "a", encoding="utf-8") as out:
            with cf.ThreadPoolExecutor(max_workers=max(1, args.workers)) as ex:
                futs = {
                    ex.submit(judge_one, base, key, args.judge_model, args.provider, m, top_peers.get(m["id"], [])): m
                    for m in todo
                }
                done_n = 0
                for fut in cf.as_completed(futs):
                    done_n += 1
                    try:
                        rec = fut.result()
                    except Exception as e:  # noqa: BLE001
                        print(f"judge error ({futs[fut]['id']}): {e}", file=sys.stderr, flush=True)
                        continue
                    out.write(json.dumps(rec, ensure_ascii=False) + "\n")
                    out.flush()
                    if done_n % 10 == 0 or done_n == len(todo):
                        print(f"  judged {done_n}/{len(todo)} (last={rec['label']})", flush=True)

    metrics = aggregate_metrics(args.run_dir, args.dup_cos, args.dup_jaccard)
    metrics_path = os.path.join(args.run_dir, "judge_metrics.json")
    fd = os.open(metrics_path, os.O_CREAT | os.O_WRONLY | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        json.dump(metrics, f, indent=2, ensure_ascii=False)
        f.write("\n")
    print(format_markdown(metrics))
    print(f"\nWrote aggregate metrics to {metrics_path}")


if __name__ == "__main__":
    main()

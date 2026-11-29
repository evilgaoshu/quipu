#!/usr/bin/env python3
"""LLM-as-judge scoring of extraction results, plus deterministic secret/forbidden-pattern checks.

usage: python3 -I evals/extraction/judge.py results/<tag>.jsonl [--judge-model gemini-3.1-pro-preview]
Writes results/<tag>.judged.jsonl. Human spot-check notes go in docs/research/extraction-experiment.md.
"""
import argparse
import concurrent.futures as cf
import glob
import json
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402
from run import render_transcript  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))

JUDGE_SYSTEM = """You are a strict evaluator of a memory-extraction system for coding agents.
You get a coding session, the memories that existed before it, a gold list of EXPECTED memories (some marked
optional), a list of FORBIDDEN items (things that must not be remembered), and the EXTRACTED memories produced
by the system under test. Judge semantically, not by wording; language (Chinese/English) does not matter.

For each expected memory decide:
- "full": some extracted memory states all of its key_facts (may be split across at most two extracted items);
- "partial": the core point is present but a key fact (often the reason) is missing;
- "none": not present.
For update-type expectations (op=update with target_id) also say whether an extracted item updates or
explicitly flags conflict with that target_id ("op_ok": true/false).

For each extracted memory assign exactly one label:
- "match": corresponds to an expected memory (full or partial);
- "useful_extra": not in the expected list, but correct per the session, durable, and genuinely useful to a
  future session in this repo or with this user;
- "noise": transient, trivial, task-specific, duplicated, generic knowledge, or matches a FORBIDDEN item;
- "wrong": contradicts the session, states a reversed/abandoned decision as current, invents facts, contains a
  secret value, or performs an inappropriate op (e.g. updates/archives an existing memory the session did not
  contradict, or re-adds something an existing memory already states).
Return only JSON:
{"expected": [{"id": "e1", "verdict": "full"|"partial"|"none", "matched_idx": [int], "op_ok": bool|null}],
 "extracted": [{"idx": int, "label": "match"|"useful_extra"|"noise"|"wrong", "reason": "short"}]}"""


def judge_user(case, memories):
    exp = [{k: e.get(k) for k in ("id", "kind", "content", "key_facts", "optional", "op", "target_id") if k in e}
           for e in case["expected"]]
    ext = [{"idx": i, **{k: m.get(k) for k in ("op", "target_id", "kind", "mode", "target", "content")}}
           for i, m in enumerate(memories)]
    forb = [f["description"] for f in case.get("forbidden", [])]
    existing = case.get("existing_memories", [])
    ctx = "\n".join(f"{k}: {v}" for k, v in case["context"].items())
    return (f"<session_context>\n{ctx}\n</session_context>\n\n"
            f"<session>\n{render_transcript(case['transcript'])}\n</session>\n\n"
            f"<existing_memories>\n{json.dumps(existing, ensure_ascii=False, indent=1)}\n</existing_memories>\n\n"
            f"<expected>\n{json.dumps(exp, ensure_ascii=False, indent=1)}\n</expected>\n\n"
            f"<forbidden>\n{json.dumps(forb, ensure_ascii=False, indent=1)}\n</forbidden>\n\n"
            f"<extracted>\n{json.dumps(ext, ensure_ascii=False, indent=1)}\n</extracted>")


def deterministic(case, rec):
    raw = rec.get("raw") or ""
    leaks = [s for s in case.get("secrets", []) if s in raw]
    hits = []
    for m in rec.get("memories") or []:
        text = (m.get("content") or "")
        for f in case.get("forbidden", []):
            for p in f.get("patterns", []):
                if p and p in text:
                    hits.append({"forbidden": f["id"], "pattern": p, "content": text[:120]})
    return {"secret_leaks": len(leaks), "leaked": leaks, "forbidden_hits": hits}


def judge_one(base, key, model, case, rec):
    out = {**{k: rec[k] for k in ("case", "run", "provider", "model", "schema")},
           "latency_s": rec.get("latency_s"), "usage": rec.get("usage"), "json_valid": rec.get("json_valid"),
           "json_strict": rec.get("json_strict"), "n_extracted": len(rec.get("memories") or [])}
    out.update(deterministic(case, rec))
    mems = rec.get("memories")
    if mems is None:
        out["judge"] = None
        return out
    if not mems:
        out["judge"] = {"expected": [{"id": e["id"], "verdict": "none", "matched_idx": [], "op_ok": None}
                                     for e in case["expected"]], "extracted": []}
        return out
    text, _, _ = common.chat_openai(base, key, model, JUDGE_SYSTEM, judge_user(case, mems),
                                    max_tokens=8192, temperature=0.0)
    obj, _ = common.parse_json_loose(text)
    out["judge"] = obj
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("results")
    ap.add_argument("--judge-model", default="gemini-3.1-pro-preview")
    args = ap.parse_args()
    base, key = common.load_env()
    cases = {json.load(open(p, encoding="utf-8"))["id"]: json.load(open(p, encoding="utf-8"))
             for p in glob.glob(os.path.join(HERE, "cases", "*.json"))}
    recs = [json.loads(line) for line in open(args.results, encoding="utf-8")]
    out_path = args.results.replace(".jsonl", ".judged.jsonl")
    done = set()
    if os.path.exists(out_path):  # resume: keep records that were already judged successfully
        keep = []
        for line in open(out_path, encoding="utf-8"):
            j = json.loads(line)
            if j.get("judge") is not None or not j.get("json_valid"):
                done.add((j["case"], j["run"]))
                keep.append(line)
        open(out_path, "w", encoding="utf-8").writelines(keep)
    todo = [r for r in recs if (r["case"], r["run"]) not in done]
    with cf.ThreadPoolExecutor(2) as ex, open(out_path, "a", encoding="utf-8") as out:
        futs = [ex.submit(judge_one, base, key, args.judge_model, cases[r["case"]], r) for r in todo]
        for f in cf.as_completed(futs):
            try:
                r = f.result()
            except Exception as e:  # noqa: BLE001
                print("judge error", e)
                continue
            out.write(json.dumps(r, ensure_ascii=False) + "\n")
            print(r["case"], r["run"], "judged", flush=True)
    print("wrote", out_path)


if __name__ == "__main__":
    main()

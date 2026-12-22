#!/usr/bin/env python3
"""Run the extraction prompt over all synthetic cases.

usage:
  python3 -I evals/extraction/run.py --provider openai --model gemini-4-hydrogen --tag hydrogen-openai --runs 2
  python3 -I evals/extraction/run.py --provider gemini --model gemini-4-hydrogen --tag hydrogen-native --schema

Writes evals/extraction/results/<tag>.jsonl (one line per case x run). Results contain model output only;
inputs are the committed synthetic cases.
"""
import argparse
import concurrent.futures as cf
import glob
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))
TOOL_RESULT_LIMIT = 1500


def load_prompt(name="prompt.md"):
    blocks = re.findall(r"```text\n(.*?)```", open(os.path.join(HERE, name), encoding="utf-8").read(), re.S)
    return blocks[0].strip(), blocks[1].strip()


def render_transcript(entries):
    """Render Claude-Code-style transcript entries into compact text, as the Go extractor would."""
    lines = []
    for e in entries:
        msg = e.get("message", {})
        role = msg.get("role", e.get("type"))
        content = msg.get("content")
        if isinstance(content, str):
            lines.append(f"[{role}] {content}")
            continue
        for block in content or []:
            t = block.get("type")
            if t == "text":
                lines.append(f"[{role}] {block['text']}")
            elif t == "tool_use":
                lines.append(f"[tool_use {block.get('name')}] {json.dumps(block.get('input'), ensure_ascii=False)}")
            elif t == "tool_result":
                c = block.get("content")
                if isinstance(c, list):
                    c = "\n".join(x.get("text", "") for x in c if isinstance(x, dict))
                c = str(c)
                if len(c) > TOOL_RESULT_LIMIT:
                    c = c[:TOOL_RESULT_LIMIT] + " …[truncated]"
                lines.append(f"[tool_result] {c}")
    return "\n".join(lines)


def build_user(case, template):
    ctx = case["context"]
    context = "\n".join(f"{k}: {v}" for k, v in ctx.items())
    existing = "\n".join(
        f"- id={m['id']} kind={m['kind']} mode={m.get('mode', 'auto')} trust={m.get('trust', 'agent')}: {m['content']}"
        for m in case.get("existing_memories", [])) or "(none)"
    return (template.replace("{{context}}", context).replace("{{existing}}", existing)
            .replace("{{current_summary}}", "(none)")
            .replace("{{transcript}}", render_transcript(case["transcript"])))


def run_one(args, base, key, system, template, schema, case, run_idx):
    user = build_user(case, template)
    rec = {"case": case["id"], "run": run_idx, "provider": args.provider, "model": args.model,
           "schema": bool(args.schema), "prompt": args.prompt}
    try:
        if args.provider == "openai":
            text, usage, dt = common.chat_openai(base, key, args.model, system, user,
                                                 max_tokens=args.max_tokens, json_mode=not args.no_json_mode)
        else:
            text, usage, dt = common.chat_gemini(base, key, args.model, system, user,
                                                 schema=schema if args.schema else None, max_tokens=args.max_tokens)
        obj, strict = common.parse_json_loose(text)
        valid = isinstance(obj, dict) and isinstance(obj.get("memories"), list)
        rec.update({"latency_s": round(dt, 2), "usage": usage, "raw": text, "json_strict": strict,
                    "json_valid": valid, "memories": obj.get("memories") if valid else None})
    except Exception as e:  # noqa: BLE001
        rec.update({"error": str(e)[:500], "json_valid": False, "memories": None})
    return rec


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--provider", choices=["openai", "gemini"], required=True)
    ap.add_argument("--model", required=True)
    ap.add_argument("--tag", required=True)
    ap.add_argument("--runs", type=int, default=1)
    ap.add_argument("--schema", action="store_true", help="gemini only: send responseSchema")
    ap.add_argument("--no-json-mode", action="store_true", help="openai only: omit response_format")
    ap.add_argument("--max-tokens", type=int, default=8192)
    ap.add_argument("--cases", default=os.path.join(HERE, "cases", "*.json"))
    ap.add_argument("--workers", type=int, default=5)
    ap.add_argument("--prompt", default="prompt.md", help="prompt file in evals/extraction/")
    args = ap.parse_args()

    base, key = common.load_env()
    system, template = load_prompt(args.prompt)
    schema = json.load(open(os.path.join(HERE, "schema.json")))
    cases = [json.load(open(p, encoding="utf-8")) for p in sorted(glob.glob(args.cases))]
    os.makedirs(os.path.join(HERE, "results"), exist_ok=True)
    out_path = os.path.join(HERE, "results", f"{args.tag}.jsonl")
    jobs = [(c, r) for r in range(args.runs) for c in cases]
    with cf.ThreadPoolExecutor(args.workers) as ex, open(out_path, "w", encoding="utf-8") as out:
        futs = [ex.submit(run_one, args, base, key, system, template, schema, c, r) for c, r in jobs]
        for f in cf.as_completed(futs):
            rec = f.result()
            out.write(json.dumps(rec, ensure_ascii=False) + "\n")
            out.flush()
            n = len(rec["memories"]) if rec.get("memories") is not None else "ERR"
            print(f"{rec['case']} run{rec['run']}: memories={n} latency={rec.get('latency_s')} "
                  f"{rec.get('error', '')[:120]}", flush=True)
    print("wrote", out_path)


if __name__ == "__main__":
    main()

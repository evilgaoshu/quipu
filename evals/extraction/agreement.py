#!/usr/bin/env python3
"""kind / mode / target agreement between matched extracted memories and the gold labels."""
import glob
import json
import os
from collections import Counter

HERE = os.path.dirname(os.path.abspath(__file__))
cases = {}
for p in glob.glob(os.path.join(HERE, "cases", "*.json")):
    c = json.load(open(p, encoding="utf-8"))
    cases[c["id"]] = c

print("| 配置 | 匹配对数 | kind 一致 | mode 一致 | target 一致（仅标注了 personal 的） |")
print("|---|---|---|---|---|")
for jp in sorted(glob.glob(os.path.join(HERE, "results", "*.judged.jsonl"))):
    tag = os.path.basename(jp).replace(".judged.jsonl", "")
    raw = {}
    for line in open(jp.replace(".judged.jsonl", ".jsonl"), encoding="utf-8"):
        r = json.loads(line)
        raw[(r["case"], r["run"])] = r
    n = Counter()
    for line in open(jp, encoding="utf-8"):
        j = json.loads(line)
        if not j.get("judge"):
            continue
        mems = raw[(j["case"], j["run"])].get("memories") or []
        gold = {e["id"]: e for e in cases[j["case"]]["expected"]}
        for v in j["judge"].get("expected", []):
            idx = (v.get("matched_idx") or [None])[0]
            if v.get("verdict") == "none" or idx is None or idx >= len(mems) or v["id"] not in gold:
                continue
            g, m = gold[v["id"]], mems[idx]
            n["pairs"] += 1
            n["kind"] += g["kind"] == m.get("kind")
            n["mode"] += g["mode"] == m.get("mode")
            if g.get("target") == "personal":
                n["tp"] += 1
                n["target"] += m.get("target") == "personal"
    p = n["pairs"] or 1
    print(f"| {tag} | {n['pairs']} | {100 * n['kind'] / p:.0f}% | {100 * n['mode'] / p:.0f}% | "
          f"{n['target']}/{n['tp']} |")

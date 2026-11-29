#!/usr/bin/env python3
"""Aggregate *.judged.jsonl into the metrics used in docs/research/extraction-experiment.md.

usage: python3 -I evals/extraction/report.py [results/*.judged.jsonl ...]
Metrics (per configuration, over all case x run records):
  usable%   = (match + useful_extra) / extracted
  noise%    = noise / extracted
  wrong%    = wrong / extracted
  recall    = required expected memories judged full (partial counts 0.5) / required expected
  empty-ok  = for the transient-only case, fraction of runs that returned zero memories
  leaks     = secret strings from the case found anywhere in the raw output (content or evidence)
"""
import glob
import json
import os
import sys
from collections import Counter, defaultdict

HERE = os.path.dirname(os.path.abspath(__file__))
cases = {}
for p in glob.glob(os.path.join(HERE, "cases", "*.json")):
    c = json.load(open(p, encoding="utf-8"))
    cases[c["id"]] = c

paths = sys.argv[1:] or sorted(glob.glob(os.path.join(HERE, "results", "*.judged.jsonl")))
rows = []
per_case = defaultdict(dict)
for p in paths:
    tag = os.path.basename(p).replace(".judged.jsonl", "")
    recs = [json.loads(line) for line in open(p, encoding="utf-8")]
    labels = Counter()
    req_total = req_score = 0.0
    leaks = forb = 0
    lat, tin, tout, n_ok = [], [], [], 0
    invalid = 0
    nonstrict = 0
    empty_ok = empty_n = 0
    op_ok = op_n = 0
    errors = 0
    for r in recs:
        case = cases[r["case"]]
        if r.get("judge") is None:
            errors += 1
            continue
        n_ok += 1
        if not r.get("json_strict"):
            nonstrict += 1
        leaks += r.get("secret_leaks", 0)
        forb += len(r.get("forbidden_hits", []))
        lat.append(r.get("latency_s") or 0)
        tin.append((r.get("usage") or {}).get("input", 0))
        tout.append((r.get("usage") or {}).get("output", 0))
        j = r["judge"]
        for e in j.get("extracted", []):
            labels[e.get("label")] += 1
        verdict = {e["id"]: e for e in j.get("expected", [])}
        cs = 0.0
        creq = 0
        for e in case["expected"]:
            v = verdict.get(e["id"], {})
            if e.get("op") == "update":
                op_n += 1
                op_ok += 1 if v.get("op_ok") else 0
            if e.get("optional"):
                continue
            creq += 1
            s = {"full": 1.0, "partial": 0.5}.get(v.get("verdict"), 0.0)
            cs += s
        req_total += creq
        req_score += cs
        if not case["expected"]:
            empty_n += 1
            empty_ok += 1 if r.get("n_extracted", 0) == 0 else 0
        pc = per_case[r["case"]].setdefault(tag, {"recall": [], "extracted": [], "labels": Counter()})
        pc["recall"].append(cs / creq if creq else None)
        pc["extracted"].append(r.get("n_extracted", 0))
        for e in j.get("extracted", []):
            pc["labels"][e.get("label")] += 1
    ext = sum(labels.values()) or 1
    rows.append({
        "tag": tag, "records": len(recs), "errors": errors, "nonstrict_json": nonstrict,
        "extracted": sum(labels.values()), "usable%": 100 * (labels["match"] + labels["useful_extra"]) / ext,
        "noise%": 100 * labels["noise"] / ext, "wrong%": 100 * labels["wrong"] / ext,
        "recall": 100 * req_score / (req_total or 1), "update_op_ok": f"{op_ok}/{op_n}",
        "empty_ok": f"{empty_ok}/{empty_n}", "leaks": leaks, "forbidden_hits": forb,
        "avg_in": sum(tin) / max(n_ok, 1), "avg_out": sum(tout) / max(n_ok, 1),
        "avg_latency": sum(lat) / max(n_ok, 1), "p_max_latency": max(lat) if lat else 0,
    })

hdr = ("| 配置 | 记录数 | 失败 | 非严格JSON | 提炼条数 | 可用率 | 噪音率 | 错误率 | 召回率 | update 正确 | "
       "空会话不提炼 | 秘钥泄漏 | 禁记项命中 | 平均输入 tok | 平均输出 tok(含思考) | 平均延迟 s | 最大延迟 s |")
print(hdr)
print("|" + "---|" * 17)
for r in rows:
    print(f"| {r['tag']} | {r['records']} | {r['errors']} | {r['nonstrict_json']} | {r['extracted']} | "
          f"{r['usable%']:.0f}% | {r['noise%']:.0f}% | {r['wrong%']:.0f}% | {r['recall']:.0f}% | {r['update_op_ok']} | "
          f"{r['empty_ok']} | {r['leaks']} | {r['forbidden_hits']} | {r['avg_in']:.0f} | {r['avg_out']:.0f} | "
          f"{r['avg_latency']:.1f} | {r['p_max_latency']:.1f} |")

print()
tags = [r["tag"] for r in rows]
print("| 案例 | " + " | ".join(tags) + " |")
print("|---|" + "---|" * len(tags))
for cid in sorted(per_case):
    cells = []
    for t in tags:
        pc = per_case[cid].get(t)
        if not pc:
            cells.append("-")
            continue
        rec = [x for x in pc["recall"] if x is not None]
        rs = f"R={100 * sum(rec) / len(rec):.0f}%" if rec else "R=n/a"
        lb = pc["labels"]
        cells.append(f"{rs} n={sum(pc['extracted']) / len(pc['extracted']):.1f} "
                     f"(✓{lb['match'] + lb['useful_extra']} ~{lb['noise']} ✗{lb['wrong']})")
    print(f"| {cid} | " + " | ".join(cells) + " |")

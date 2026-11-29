#!/usr/bin/env python3
"""Print results.json as a markdown table."""
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
d = json.load(open(sys.argv[1] if len(sys.argv) > 1 else os.path.join(HERE, "results.json")))
types = ["easy", "hard", "en-en", "zh-zh", "zh-en", "en-zh", "mixed", "ident"]
print("| 配置 | recall@5 | MRR | hit@1 | " + " | ".join(f"{t} R@5" for t in types) + " | 未全召回的查询 |")
print("|---|---|---|---|" + "---|" * len(types) + "---|")
for n, r in d["results"].items():
    s = r["summary"]
    cells = " | ".join(f"{s[t]['recall@5']:.2f}" for t in types)
    print(f"| {n} | {s['all']['recall@5']:.3f} | {s['all']['mrr']:.3f} | {s['all']['hit@1']:.3f} | {cells} | "
          f"{', '.join(r['misses'])} |")

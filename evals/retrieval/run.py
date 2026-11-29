#!/usr/bin/env python3
"""Retrieval eval: gemini-embedding-2 at several output dimensions / task types vs SQLite FTS5 BM25 vs RRF.

usage: python3 -I evals/retrieval/run.py [--out evals/retrieval/results.json]
Needs QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY (from ~/.config/quipu/dev.env).
"""
import argparse
import json
import math
import os
import re
import sqlite3
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(HERE, "..", "extraction"))
import common  # noqa: E402

K = 5
RRF_K = 60


def load(name):
    return [json.loads(line) for line in open(os.path.join(HERE, name), encoding="utf-8") if line.strip()]


def normalize(v):
    n = math.sqrt(sum(x * x for x in v)) or 1.0
    return [x / n for x in v]


def embed_native(base, key, model, texts, dim, task):
    reqs = []
    for t in texts:
        r = {"model": f"models/{model}", "content": {"parts": [{"text": t}]}}
        if dim:
            r["outputDimensionality"] = dim
        if task:
            r["taskType"] = task
        reqs.append(r)
    out, dt = common.http_json(f"{base}/v1beta/models/{model}:batchEmbedContents", {"requests": reqs},
                               {"x-goog-api-key": key})
    return [normalize(e["values"]) for e in out["embeddings"]], dt


def embed_openai(base, key, model, texts, dim):
    body = {"model": model, "input": texts}
    if dim:
        body["dimensions"] = dim
    out, dt = common.http_json(f"{base}/v1/embeddings", body, {"Authorization": f"Bearer {key}"})
    data = sorted(out["data"], key=lambda d: d["index"])
    return [normalize(d["embedding"]) for d in data], dt


def cos(a, b):
    return sum(x * y for x, y in zip(a, b))


def rank_dense(qv, mvs, ids):
    scored = sorted(((cos(qv, mv), i) for mv, i in zip(mvs, ids)), reverse=True)
    return [i for _, i in scored]


CJK = re.compile(r"[㐀-鿿]+")
LATIN = re.compile(r"[A-Za-z0-9_.]+")


def cjk_bigrams(text):
    """Rewrite CJK runs as space-separated overlapping bigrams so unicode61 can index Chinese."""
    def repl(m):
        run = m.group()
        return " " + " ".join(run[i:i + 2] for i in range(max(1, len(run) - 1))) + " "
    return CJK.sub(repl, text)


def fts_query(q, tokenizer, op="OR"):
    if tokenizer == "bigram":
        terms = [t for t in re.split(r"[^\w.]+", cjk_bigrams(q)) if t]
        terms = list(dict.fromkeys(t.strip(".") for t in terms if t.strip(".")))
        return f" {op} ".join(f'"{t}"' for t in terms)
    terms = []
    for w in LATIN.findall(q):
        w = w.strip(".")
        if tokenizer == "trigram" and len(w) < 3:
            continue
        if w:
            terms.append(w)
    for run in CJK.findall(q):
        if tokenizer == "trigram":
            terms += [run[i:i + 3] for i in range(max(1, len(run) - 2))] if len(run) >= 3 else []
        else:
            terms.append(run)
    terms = list(dict.fromkeys(t.replace('"', "") for t in terms))
    return f" {op} ".join(f'"{t}"' for t in terms)


def build_fts(memories, tokenizer):
    db = sqlite3.connect(":memory:")
    tok = "trigram" if tokenizer == "trigram" else "unicode61"
    db.execute(f"CREATE VIRTUAL TABLE m USING fts5(id UNINDEXED, content, tokenize='{tok}')")
    conv = cjk_bigrams if tokenizer == "bigram" else (lambda s: s)
    db.executemany("INSERT INTO m(id, content) VALUES (?, ?)", [(m["id"], conv(m["content"])) for m in memories])
    return db


def rank_fts(db, q, tokenizer, op="OR"):
    expr = fts_query(q, tokenizer, op)
    if not expr:
        return []
    try:
        rows = db.execute("SELECT id FROM m WHERE m MATCH ? ORDER BY bm25(m) LIMIT 50", (expr,)).fetchall()
    except sqlite3.OperationalError:
        return []
    return [r[0] for r in rows]


def rrf(*rankings, weights=None):
    score = {}
    weights = weights or [1.0] * len(rankings)
    for r, w in zip(rankings, weights):
        for pos, i in enumerate(r):
            score[i] = score.get(i, 0) + w / (RRF_K + pos + 1)
    return [i for i, _ in sorted(score.items(), key=lambda x: -x[1])]


def metrics(ranked, relevant):
    rel = set(relevant)
    top = ranked[:K]
    recall = len(rel & set(top)) / len(rel)
    rr = next((1.0 / (p + 1) for p, i in enumerate(ranked) if i in rel), 0.0)
    return {"recall@5": recall, "mrr": rr, "hit@1": 1.0 if ranked[:1] and ranked[0] in rel else 0.0}


def aggregate(per_query, queries):
    out = {}
    groups = {"all": [q["id"] for q in queries]}
    for q in queries:
        groups.setdefault(q["type"], []).append(q["id"])
        groups.setdefault("hard" if q.get("hard") else "easy", []).append(q["id"])
    for g, ids in groups.items():
        out[g] = {m: round(sum(per_query[i][m] for i in ids) / len(ids), 3) for m in ("recall@5", "mrr", "hit@1")}
        out[g]["n"] = len(ids)
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default=os.path.join(HERE, "results.json"))
    args = ap.parse_args()
    base, key = common.load_env()
    model = os.environ.get("QUIPU_TEST_EMBED_MODEL", "gemini-embedding-2")
    mems, queries = load("memories.jsonl"), load("queries.jsonl")
    mids = [m["id"] for m in mems]
    mtexts = [m["content"] for m in mems]
    qtexts = [q["query"] for q in queries]

    rankings, info = {}, {}
    dense_cfgs = [(d, t) for d in (256, 768, 1536, 3072) for t in (False, True)]
    for dim, task in dense_cfgs:
        name = f"dense-{dim}{'-task' if task else ''}"
        mv, dt1 = embed_native(base, key, model, mtexts, dim, "RETRIEVAL_DOCUMENT" if task else None)
        qv, dt2 = embed_native(base, key, model, qtexts, dim, "RETRIEVAL_QUERY" if task else None)
        info[name] = {"dim_returned": len(mv[0]), "latency_docs_s": round(dt1, 2), "latency_queries_s": round(dt2, 2)}
        rankings[name] = {q["id"]: rank_dense(v, mv, mids) for q, v in zip(queries, qv)}
        if dim == 768:
            info.setdefault("_vectors_768", {})["task" if task else "plain"] = qv[0]
        time.sleep(1)
    # does taskType change the vector at all?
    v = info.pop("_vectors_768")
    info["taskType_cosine_same_text_768"] = round(cos(v["plain"], v["task"]), 4)

    # OpenAI-compatible endpoint: does it honour `dimensions`?
    try:
        ov, dt = embed_openai(base, key, model, qtexts[:2], 768)
        info["openai_compat"] = {"requested_dim": 768, "dim_returned": len(ov[0]), "latency_s": round(dt, 2)}
    except Exception as e:  # noqa: BLE001
        info["openai_compat"] = {"error": str(e)[:200]}

    for tok in ("unicode61", "trigram", "bigram"):
        db = build_fts(mems, tok)
        rankings[f"fts5-{tok}"] = {q["id"]: rank_fts(db, q["query"], tok) for q in queries}
        if tok == "trigram":
            rankings["fts5-trigram-AND"] = {q["id"]: rank_fts(db, q["query"], tok, op="AND") for q in queries}

    for dname in ("dense-768", "dense-1536", "dense-3072"):
        rankings[f"rrf({dname}+trigram)"] = {
            q["id"]: rrf(rankings[dname][q["id"]], rankings["fts5-trigram"][q["id"]]) for q in queries}
        rankings[f"rrf-w({dname}+0.3*trigram)"] = {
            q["id"]: rrf(rankings[dname][q["id"]], rankings["fts5-trigram"][q["id"]], weights=[1.0, 0.3])
            for q in queries}
        rankings[f"rrf({dname}+trigram-AND)"] = {
            q["id"]: rrf(rankings[dname][q["id"]], rankings["fts5-trigram-AND"][q["id"]]) for q in queries}
        rankings[f"rrf({dname}+bigram)"] = {
            q["id"]: rrf(rankings[dname][q["id"]], rankings["fts5-bigram"][q["id"]]) for q in queries}

    results = {}
    for name, rk in rankings.items():
        per_q = {q["id"]: metrics(rk[q["id"]], q["relevant"]) for q in queries}
        results[name] = {"summary": aggregate(per_q, queries),
                         "misses": [q["id"] for q in queries if per_q[q["id"]]["recall@5"] < 1.0]}
    json.dump({"model": model, "k": K, "info": info, "results": results}, open(args.out, "w"), indent=1,
              ensure_ascii=False)
    print(f"{'config':32s} {'R@5':>6s} {'MRR':>6s} {'H@1':>6s} | zh-en R@5  en-zh R@5  zh-zh R@5")
    for name, r in results.items():
        s = r["summary"]
        print(f"{name:32s} {s['all']['recall@5']:6.3f} {s['all']['mrr']:6.3f} {s['all']['hit@1']:6.3f} | "
              f"{s['zh-en']['recall@5']:9.3f} {s['en-zh']['recall@5']:9.3f} {s['zh-zh']['recall@5']:9.3f}")
    print(json.dumps(info, indent=1))


if __name__ == "__main__":
    main()

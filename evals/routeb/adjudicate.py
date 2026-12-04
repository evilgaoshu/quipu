#!/usr/bin/env python3
"""Generate offline HTML + CSV adjudication sheets for Route B prototype eval.

Reads private daily_changes.jsonl from a routeb-eval output directory,
optionally applies deterministic stratified sampling when total rows exceed
--max-rows, and writes 0600 adjudication.html, adjudication.csv, and
sampling_manifest.json into --out-dir (must be outside git).

Run with: python3 -I evals/routeb/adjudicate.py <run_dir> [--out-dir <dir>]
"""

from __future__ import annotations

import argparse
import csv
import html
import json
import os
import random
import sys
from collections import defaultdict
from pathlib import Path

DECISIONS = ["接受", "小改后接受", "拒绝"]
REJECT_REASONS = [
    "错误或有害",
    "太泛（模板化的废话）",
    "只适用于一时",
    "已有（CLAUDE.md 里已经写了）",
    "放错位置（比如应该是子目录规则）",
    "其他",
]

CSV_COLUMNS = [
    "row_id",
    "repo",
    "date",
    "commit_sha",
    "target_file",
    "diff_op",
    "kind",
    "memory_id",
    "rendered_line",
    "prev_content",
    "overlap_status",
    "overlap_score",
    "existing_match",
    "session_key",
    "session_source",
    "is_subagent",
    "evidence",
    "decision",
    "reject_reason",
    "note",
]


def is_inside_git_repo(path: Path) -> bool:
    cur = path.resolve()
    while True:
        if (cur / ".git").exists():
            return True
        if cur.parent == cur:
            return False
        cur = cur.parent


def load_changes(path: Path) -> list[dict]:
    rows: list[dict] = []
    with path.open("r", encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if not line:
                continue
            rows.append(json.loads(line))
    return rows


def stratified_sample(rows: list[dict], max_rows: int, seed: int = 42) -> tuple[list[dict], dict]:
    """Deterministically sample rows while covering every (repo, date, kind)."""
    total = len(rows)
    if max_rows <= 0 or total <= max_rows:
        return list(rows), {
            "total_available": total,
            "selected": total,
            "sampled": False,
            "strategy": "full",
            "seed": seed,
        }

    rng = random.Random(seed)
    by_stratum: dict[tuple[str, str, str], list[dict]] = defaultdict(list)
    for r in rows:
        key = (str(r.get("repo", "")), str(r.get("date", "")), str(r.get("kind", "")))
        by_stratum[key].append(r)

    selected: list[dict] = []
    remaining: list[tuple[tuple[str, str, str], list[dict]]] = []

    # Guarantee at least 1 row per non-empty (repo, date, kind) stratum.
    for key in sorted(by_stratum.keys()):
        bucket = list(by_stratum[key])
        rng.shuffle(bucket)
        selected.append(bucket[0])
        if len(bucket) > 1:
            remaining.append((key, bucket[1:]))

    if len(selected) < max_rows:
        need = max_rows - len(selected)
        pool_total = sum(len(b) for _, b in remaining)
        if pool_total <= need:
            for _, b in remaining:
                selected.extend(b)
        else:
            # Proportional allocation with largest-remainder rounding.
            quotas: list[tuple[float, tuple[str, str, str], list[dict]]] = []
            allocated = 0
            per_key: dict[tuple[str, str, str], int] = {}
            for key, b in remaining:
                exact = need * len(b) / pool_total
                base = min(len(b), int(exact))
                per_key[key] = base
                allocated += base
                quotas.append((exact - base, key, b))
            quotas.sort(key=lambda x: (-x[0], x[1]))
            for _, key, b in quotas:
                if allocated >= need:
                    break
                if per_key[key] < len(b):
                    per_key[key] += 1
                    allocated += 1
            for key, b in remaining:
                selected.extend(b[: per_key[key]])

    # Restore original chronological order.
    sel_ids = {r["row_id"] for r in selected}
    ordered = [r for r in rows if r["row_id"] in sel_ids]

    strata_counts: dict[str, int] = defaultdict(int)
    for r in ordered:
        k = f"{r.get('repo', '')}|{r.get('date', '')}|{r.get('kind', '')}"
        strata_counts[k] += 1

    return ordered, {
        "total_available": total,
        "selected": len(ordered),
        "sampled": True,
        "strategy": "stratified_by_repo_date_kind",
        "seed": seed,
        "strata_counts": dict(sorted(strata_counts.items())),
    }


def flatten_row(r: dict) -> dict[str, str]:
    ov = r.get("overlap") or {}
    match_desc = ""
    if ov.get("best_line"):
        loc = f"{ov.get('best_file', '')}:{ov.get('best_line_no', '')}"
        sec = ov.get("best_section", "")
        prefix = f"[{loc}" + (f" / {sec}" if sec else "") + "] "
        match_desc = prefix + str(ov.get("best_line", ""))
    return {
        "row_id": str(r.get("row_id", "")),
        "repo": str(r.get("repo", "")),
        "date": str(r.get("date", "")),
        "commit_sha": str(r.get("commit_sha", ""))[:8],
        "target_file": str(r.get("target_file", "CLAUDE.md")),
        "diff_op": str(r.get("diff_op", "add")),
        "kind": str(r.get("kind", "")),
        "memory_id": str(r.get("memory_id", "")),
        "rendered_line": str(r.get("rendered_line", "")),
        "prev_content": str(r.get("prev_content", "")),
        "overlap_status": str(ov.get("status", "novel")),
        "overlap_score": f"{float(ov.get('score', 0.0)):.3f}",
        "existing_match": match_desc,
        "session_key": str(r.get("session_key", "")),
        "session_source": str(r.get("session_source", "")),
        "is_subagent": "true" if r.get("is_subagent") else "false",
        "evidence": str(r.get("evidence", "")),
        "decision": "",
        "reject_reason": "",
        "note": "",
    }


def write_csv(path: Path, flat_rows: list[dict[str, str]]) -> None:
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8-sig", newline="") as fh:
        w = csv.DictWriter(fh, fieldnames=CSV_COLUMNS)
        w.writeheader()
        for row in flat_rows:
            w.writerow(row)
    os.chmod(path, 0o600)


def build_html(flat_rows: list[dict[str, str]], summary: dict, manifest: dict) -> str:
    data_json = json.dumps(flat_rows, ensure_ascii=False).replace("</", "<\\/")
    reasons_json = json.dumps(REJECT_REASONS, ensure_ascii=False)
    est_min = max(5, round(len(flat_rows) * 0.4))
    title = f"Quipu Route B 裁决表（{len(flat_rows)} 条，预计 {est_min} 分钟）"
    repo_label = html.escape(str(summary.get("project", "quipu")))
    model_label = html.escape(str(summary.get("llm_model", "")))
    sampling_note = (
        f"全量覆盖（{manifest['selected']}/{manifest['total_available']} 条）"
        if not manifest.get("sampled")
        else f"分层抽样（{manifest['selected']}/{manifest['total_available']} 条，按 repo×date×kind 覆盖，seed={manifest.get('seed')}）"
    )
    return f"""<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>{html.escape(title)}</title>
<style>
  :root {{
    --bg: #f7f7f5; --card: #ffffff; --border: #deded9; --text: #1c1c1a; --muted: #666660;
    --acc: #146c43; --acc-bg: #e7f6ee; --mod: #9a5b00; --mod-bg: #fff4df;
    --rej: #b42318; --rej-bg: #fdeceb; --dup: #7a2e0e; --dup-bg: #ffeedf;
    --part: #735c0f; --part-bg: #fff8db; --nov: #1d4ed8; --nov-bg: #eaf1ff;
  }}
  * {{ box-sizing: border-box; }}
  body {{ margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Noto Sans SC", sans-serif; background: var(--bg); color: var(--text); line-height: 1.5; }}
  header {{ position: sticky; top: 0; z-index: 10; background: #141413; color: #f5f5f2; padding: 14px 20px; border-bottom: 1px solid #2b2b28; }}
  header h1 {{ margin: 0 0 6px; font-size: 18px; font-weight: 600; }}
  .meta {{ font-size: 13px; color: #b8b8b0; display: flex; flex-wrap: wrap; gap: 14px; align-items: center; }}
  .toolbar {{ display: flex; flex-wrap: wrap; gap: 8px; margin-top: 10px; align-items: center; }}
  .toolbar select, .toolbar input, .toolbar button {{
    font-size: 13px; padding: 6px 10px; border-radius: 6px; border: 1px solid #444; background: #222220; color: #f5f5f2; cursor: pointer;
  }}
  .toolbar button.primary {{ background: #16a34a; border-color: #16a34a; color: #fff; font-weight: 600; }}
  .toolbar button.secondary {{ background: #2c2c29; }}
  .progress {{ height: 6px; background: #2d2d2a; border-radius: 99px; overflow: hidden; margin-top: 10px; }}
  .progress > div {{ height: 100%; background: #22c55e; width: 0%; transition: width .2s ease; }}
  main {{ max-width: 1120px; margin: 18px auto 60px; padding: 0 16px; }}
  .stats {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; margin-bottom: 16px; }}
  .stat {{ background: var(--card); border: 1px solid var(--border); border-radius: 8px; padding: 10px 12px; }}
  .stat .k {{ font-size: 12px; color: var(--muted); }}
  .stat .v {{ font-size: 20px; font-weight: 700; margin-top: 2px; }}
  .card {{ background: var(--card); border: 1px solid var(--border); border-radius: 10px; padding: 14px 16px; margin-bottom: 12px; transition: border-color .15s; }}
  .card.active {{ border-color: #111; box-shadow: 0 0 0 2px rgba(0,0,0,.08); }}
  .card.dec-accept {{ border-left: 4px solid var(--acc); }}
  .card.dec-edit {{ border-left: 4px solid var(--mod); }}
  .card.dec-reject {{ border-left: 4px solid var(--rej); }}
  .card-head {{ display: flex; flex-wrap: wrap; gap: 8px; align-items: center; font-size: 12px; color: var(--muted); margin-bottom: 8px; }}
  .badge {{ display: inline-block; padding: 2px 7px; border-radius: 999px; font-weight: 600; font-size: 11px; }}
  .b-kind {{ background: #eeeeea; color: #333; }}
  .b-add {{ background: var(--acc-bg); color: var(--acc); }}
  .b-modify {{ background: var(--mod-bg); color: var(--mod); }}
  .b-exact_or_near_dup {{ background: var(--dup-bg); color: var(--dup); }}
  .b-partial_overlap {{ background: var(--part-bg); color: var(--part); }}
  .b-novel {{ background: var(--nov-bg); color: var(--nov); }}
  .rule-box {{ background: #fafaf8; border: 1px solid #e4e4de; border-radius: 6px; padding: 10px 12px; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 13.5px; white-space: pre-wrap; word-break: break-word; margin-bottom: 8px; }}
  .sub-box {{ font-size: 12.5px; color: #444; background: #f4f4ef; border-radius: 6px; padding: 8px 10px; margin-bottom: 8px; white-space: pre-wrap; word-break: break-word; }}
  .sub-box strong {{ color: #111; }}
  .controls {{ display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-top: 8px; }}
  .btn {{ padding: 6px 12px; border-radius: 6px; border: 1px solid var(--border); background: #fff; color: var(--text); font-size: 13px; cursor: pointer; font-weight: 500; }}
  .btn.sel-accept {{ background: var(--acc); color: #fff; border-color: var(--acc); }}
  .btn.sel-edit {{ background: var(--mod); color: #fff; border-color: var(--mod); }}
  .btn.sel-reject {{ background: var(--rej); color: #fff; border-color: var(--rej); }}
  .reason-select {{ padding: 6px 8px; border-radius: 6px; border: 1px solid #d0d0ca; font-size: 13px; min-width: 240px; }}
  .note-input {{ flex: 1; min-width: 220px; padding: 6px 8px; border-radius: 6px; border: 1px solid #d0d0ca; font-size: 13px; }}
  .hint {{ font-size: 12px; color: var(--muted); margin-top: 8px; }}
</style>
</head>
<body>
<header>
  <h1>{html.escape(title)}</h1>
  <div class="meta">
    <span>仓库：{repo_label}</span>
    <span>提炼模型：{model_label}</span>
    <span>样本：{html.escape(sampling_note)}</span>
    <span id="save-status">自动保存至浏览器 localStorage</span>
  </div>
  <div class="toolbar">
    <select id="f-date"><option value="">全部日期</option></select>
    <select id="f-kind"><option value="">全部记忆类型</option></select>
    <select id="f-overlap">
      <option value="">全部重复检测状态</option>
      <option value="novel">novel（CLAUDE.md 未覆盖）</option>
      <option value="partial_overlap">partial_overlap（部分重合）</option>
      <option value="exact_or_near_dup">exact_or_near_dup（疑似已有）</option>
    </select>
    <select id="f-status">
      <option value="">全部裁决状态</option>
      <option value="pending">仅看未裁决</option>
      <option value="done">仅看已裁决</option>
      <option value="拒绝">仅看拒绝</option>
    </select>
    <button class="primary" id="btn-export">导出裁决 CSV (adjudication_filled.csv)</button>
    <label class="secondary" style="padding:6px 10px;border-radius:6px;border:1px solid #444;background:#2c2c29;font-size:13px;cursor:pointer;">
      导入已有 CSV <input type="file" id="file-import" accept=".csv" style="display:none" />
    </label>
  </div>
  <div class="progress"><div id="prog-bar"></div></div>
</header>
<main>
  <div class="stats" id="stats"></div>
  <div class="hint">快捷键：点击任意卡片聚焦后，按 <b>1</b>=接受、<b>2</b>=小改后接受、<b>3</b>=拒绝，<b>j/k</b> 切换下一条/上一条。裁决完成后点击右上角「导出裁决 CSV」，保存到 <code>$QUIPU_EVAL_PRIVATE/route-b/adjudication_filled.csv</code> 即可运行 <code>score.py</code>。</div>
  <div id="list" style="margin-top:12px;"></div>
</main>
<script>
const ROWS = {data_json};
const REASONS = {reasons_json};
const STORAGE_KEY = "quipu_route_b_adjudication_v1";
const COLUMNS = {json.dumps(CSV_COLUMNS)};

let state = {{}};
try {{
  state = JSON.parse(localStorage.getItem(STORAGE_KEY) || "{{}}");
}} catch (e) {{ state = {{}}; }}

let activeIdx = 0;
let filteredRows = ROWS;

function saveState() {{
  try {{ localStorage.setItem(STORAGE_KEY, JSON.stringify(state)); }} catch (e) {{}}
  document.getElementById("save-status").textContent = "已自动保存 (" + new Date().toLocaleTimeString() + ")";
}}

function getEntry(id) {{
  if (!state[id]) state[id] = {{ decision: "", reject_reason: "", note: "" }};
  return state[id];
}}

function populateFilters() {{
  const dates = [...new Set(ROWS.map(r => r.date))].sort();
  const kinds = [...new Set(ROWS.map(r => r.kind))].sort();
  const fd = document.getElementById("f-date");
  dates.forEach(d => {{ const o = document.createElement("option"); o.value = d; o.textContent = d; fd.appendChild(o); }});
  const fk = document.getElementById("f-kind");
  kinds.forEach(k => {{ const o = document.createElement("option"); o.value = k; o.textContent = k; fk.appendChild(o); }});
}}

function updateStats() {{
  let judged = 0, acc = 0, edit = 0, rej = 0, wrong = 0;
  ROWS.forEach(r => {{
    const s = state[r.row_id];
    if (!s || !s.decision) return;
    judged++;
    if (s.decision === "接受") acc++;
    else if (s.decision === "小改后接受") edit++;
    else if (s.decision === "拒绝") {{
      rej++;
      if (s.reject_reason === "错误或有害") wrong++;
    }}
  }});
  const pct = ROWS.length ? Math.round(judged * 100 / ROWS.length) : 0;
  document.getElementById("prog-bar").style.width = pct + "%";
  const accRate = judged ? (((acc + edit) * 100 / judged).toFixed(1) + "%") : "-";
  const wrongRate = rej ? ((wrong * 100 / rej).toFixed(1) + "%") : "-";
  document.getElementById("stats").innerHTML = `
    <div class="stat"><div class="k">已完成 / 总计</div><div class="v">${{judged}} / ${{ROWS.length}} (${{pct}}%)</div></div>
    <div class="stat"><div class="k">原样接受 / 小改接受</div><div class="v">${{acc}} / ${{edit}}</div></div>
    <div class="stat"><div class="k">拒绝（错误或有害）</div><div class="v">${{rej}} (${{wrong}})</div></div>
    <div class="stat"><div class="k">当前接受率（阈值 ≥60%）</div><div class="v">${{accRate}}</div></div>
    <div class="stat"><div class="k">错误/有害占拒绝比（≤5%）</div><div class="v">${{wrongRate}}</div></div>
  `;
}}

function escapeHtml(s) {{
  return String(s || "").replace(/[&<>"]/g, c => ({{"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}}[c]));
}}

function render() {{
  const dVal = document.getElementById("f-date").value;
  const kVal = document.getElementById("f-kind").value;
  const oVal = document.getElementById("f-overlap").value;
  const sVal = document.getElementById("f-status").value;

  filteredRows = ROWS.filter(r => {{
    if (dVal && r.date !== dVal) return false;
    if (kVal && r.kind !== kVal) return false;
    if (oVal && r.overlap_status !== oVal) return false;
    const dec = (state[r.row_id] || {{}}).decision || "";
    if (sVal === "pending" && dec) return false;
    if (sVal === "done" && !dec) return false;
    if (sVal === "拒绝" && dec !== "拒绝") return false;
    return true;
  }});
  if (activeIdx >= filteredRows.length) activeIdx = Math.max(0, filteredRows.length - 1);

  const container = document.getElementById("list");
  container.innerHTML = "";
  filteredRows.forEach((r, idx) => {{
    const ent = getEntry(r.row_id);
    const card = document.createElement("div");
    let cls = "card";
    if (idx === activeIdx) cls += " active";
    if (ent.decision === "接受") cls += " dec-accept";
    else if (ent.decision === "小改后接受") cls += " dec-edit";
    else if (ent.decision === "拒绝") cls += " dec-reject";
    card.className = cls;
    card.dataset.idx = idx;
    card.onclick = () => {{ activeIdx = idx; highlightActive(); }};

    const ovLabel = r.overlap_status === "exact_or_near_dup" ? "疑似已有" : (r.overlap_status === "partial_overlap" ? "部分重合" : "新增");
    const reasonOpts = ['<option value="">-- 选择拒绝原因（必填） --</option>'].concat(
      REASONS.map(rs => `<option value="${{escapeHtml(rs)}}" ${{ent.reject_reason === rs ? "selected" : ""}}>${{escapeHtml(rs)}}</option>`)
    ).join("");

    card.innerHTML = `
      <div class="card-head">
        <b>#${{idx + 1}}</b>
        <span>${{escapeHtml(r.row_id)}}</span>
        <span>${{escapeHtml(r.repo)}} · ${{escapeHtml(r.date)}} · commit ${{escapeHtml(r.commit_sha)}}</span>
        <span class="badge b-${{escapeHtml(r.diff_op)}}">${{escapeHtml(r.diff_op)}}</span>
        <span class="badge b-kind">${{escapeHtml(r.kind)}}</span>
        <span class="badge b-${{escapeHtml(r.overlap_status)}}">${{ovLabel}} (${{escapeHtml(r.overlap_score)}})</span>
        <span>session: ${{escapeHtml(r.session_key.slice(0,8))}} (${{escapeHtml(r.session_source)}}${{r.is_subagent === "true" ? " · subagent" : ""}})</span>
        <span>mem: ${{escapeHtml(r.memory_id)}}</span>
      </div>
      <div class="rule-box">${{escapeHtml(r.rendered_line)}}</div>
      ${{r.prev_content ? `<div class="sub-box"><strong>修改前：</strong>${{escapeHtml(r.prev_content)}}</div>` : ""}}
      ${{r.existing_match ? `<div class="sub-box"><strong>当日 CLAUDE.md 最相近行：</strong>${{escapeHtml(r.existing_match)}}</div>` : ""}}
      <div class="sub-box"><strong>来源原文片段（脱敏）：</strong>${{escapeHtml(r.evidence || "(无片段)")}}</div>
      <div class="controls">
        <button class="btn ${{ent.decision === '接受' ? 'sel-accept' : ''}}" data-act="接受">1. 接受</button>
        <button class="btn ${{ent.decision === '小改后接受' ? 'sel-edit' : ''}}" data-act="小改后接受">2. 小改后接受</button>
        <button class="btn ${{ent.decision === '拒绝' ? 'sel-reject' : ''}}" data-act="拒绝">3. 拒绝</button>
        <select class="reason-select" style="display:${{ent.decision === '拒绝' ? 'inline-block' : 'none'}}">${{reasonOpts}}</select>
        <input class="note-input" type="text" placeholder="可选备注 / 小改内容" value="${{escapeHtml(ent.note)}}" />
      </div>
    `;

    card.querySelectorAll("button[data-act]").forEach(btn => {{
      btn.onclick = (ev) => {{
        ev.stopPropagation();
        activeIdx = idx;
        setDecision(r.row_id, btn.dataset.act);
      }};
    }});
    const sel = card.querySelector(".reason-select");
    sel.onchange = (ev) => {{
      getEntry(r.row_id).reject_reason = ev.target.value;
      saveState();
      updateStats();
    }};
    const inp = card.querySelector(".note-input");
    inp.oninput = (ev) => {{
      getEntry(r.row_id).note = ev.target.value;
      saveState();
    }};
    inp.onclick = (ev) => ev.stopPropagation();
    sel.onclick = (ev) => ev.stopPropagation();
    container.appendChild(card);
  }});
  updateStats();
}}

function highlightActive() {{
  document.querySelectorAll(".card").forEach((el, i) => {{
    el.classList.toggle("active", i === activeIdx);
  }});
}}

function setDecision(rowId, dec) {{
  const ent = getEntry(rowId);
  ent.decision = dec;
  if (dec !== "拒绝") ent.reject_reason = "";
  saveState();
  render();
}}

document.addEventListener("keydown", (ev) => {{
  if (["INPUT", "SELECT", "TEXTAREA"].includes(ev.target.tagName)) return;
  if (!filteredRows.length) return;
  const cur = filteredRows[activeIdx];
  if (ev.key === "1") setDecision(cur.row_id, "接受");
  else if (ev.key === "2") setDecision(cur.row_id, "小改后接受");
  else if (ev.key === "3") setDecision(cur.row_id, "拒绝");
  else if (ev.key === "j" || ev.key === "ArrowDown") {{
    activeIdx = Math.min(filteredRows.length - 1, activeIdx + 1);
    highlightActive();
    document.querySelectorAll(".card")[activeIdx]?.scrollIntoView({{ block: "center" }});
  }} else if (ev.key === "k" || ev.key === "ArrowUp") {{
    activeIdx = Math.max(0, activeIdx - 1);
    highlightActive();
    document.querySelectorAll(".card")[activeIdx]?.scrollIntoView({{ block: "center" }});
  }}
}});

function csvCell(v) {{
  const s = String(v == null ? "" : v);
  if (/[",\\r\\n]/.test(s)) return '"' + s.replace(/"/g, '""') + '"';
  return s;
}}

document.getElementById("btn-export").onclick = () => {{
  let missingReason = 0;
  const lines = [COLUMNS.map(csvCell).join(",")];
  ROWS.forEach(r => {{
    const ent = state[r.row_id] || {{}};
    if (ent.decision === "拒绝" && !ent.reject_reason) missingReason++;
    const merged = Object.assign({{}}, r, {{
      decision: ent.decision || "",
      reject_reason: ent.reject_reason || "",
      note: ent.note || ""
    }});
    lines.push(COLUMNS.map(c => csvCell(merged[c])).join(","));
  }});
  if (missingReason > 0) {{
    alert(`提示：有 ${{missingReason}} 条“拒绝”记录尚未选择拒绝原因，导出仍会继续，建议补全后再导出。`);
  }}
  const blob = new Blob(["\\uFEFF" + lines.join("\\n") + "\\n"], {{ type: "text/csv;charset=utf-8" }});
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = "adjudication_filled.csv";
  a.click();
  URL.revokeObjectURL(url);
}};

function parseCSV(text) {{
  text = text.replace(/^\\uFEFF/, "");
  const rows = [];
  let row = [], cur = "", inQ = false;
  for (let i = 0; i < text.length; i++) {{
    const ch = text[i];
    if (inQ) {{
      if (ch === '"' && text[i+1] === '"') {{ cur += '"'; i++; }}
      else if (ch === '"') inQ = false;
      else cur += ch;
    }} else {{
      if (ch === '"') inQ = true;
      else if (ch === ",") {{ row.push(cur); cur = ""; }}
      else if (ch === "\\r") continue;
      else if (ch === "\\n") {{ row.push(cur); rows.push(row); row = []; cur = ""; }}
      else cur += ch;
    }}
  }}
  if (cur.length || row.length) {{ row.push(cur); rows.push(row); }}
  return rows;
}}

document.getElementById("file-import").onchange = (ev) => {{
  const f = ev.target.files[0];
  if (!f) return;
  const reader = new FileReader();
  reader.onload = () => {{
    const parsed = parseCSV(reader.result);
    if (parsed.length < 2) return;
    const hdr = parsed[0];
    const idIdx = hdr.indexOf("row_id");
    const decIdx = hdr.indexOf("decision");
    const rsnIdx = hdr.indexOf("reject_reason");
    const noteIdx = hdr.indexOf("note");
    if (idIdx < 0 || decIdx < 0) {{ alert("CSV 缺少 row_id 或 decision 列"); return; }}
    for (let i = 1; i < parsed.length; i++) {{
      const r = parsed[i];
      const id = r[idIdx];
      if (!id) continue;
      state[id] = {{
        decision: r[decIdx] || "",
        reject_reason: rsnIdx >= 0 ? (r[rsnIdx] || "") : "",
        note: noteIdx >= 0 ? (r[noteIdx] || "") : ""
      }};
    }}
    saveState();
    render();
  }};
  reader.readAsText(f, "utf-8");
}};

["f-date", "f-kind", "f-overlap", "f-status"].forEach(id => {{
  document.getElementById(id).onchange = () => {{ activeIdx = 0; render(); }};
}});

populateFilters();
render();
</script>
</body>
</html>
"""


def generate(run_dir: Path, out_dir: Path, max_rows: int = 180, seed: int = 42, allow_in_repo: bool = False) -> dict:
    if not allow_in_repo and is_inside_git_repo(out_dir):
        raise ValueError(f"refusing to write private adjudication files inside git repo: {out_dir}")
    out_dir.mkdir(parents=True, exist_ok=True)
    os.chmod(out_dir, 0o700)

    changes_path = run_dir / "daily_changes.jsonl"
    summary_path = run_dir / "summary.json"
    rows = load_changes(changes_path)
    summary = json.loads(summary_path.read_text(encoding="utf-8")) if summary_path.exists() else {}

    selected, manifest = stratified_sample(rows, max_rows=max_rows, seed=seed)
    flat_rows = [flatten_row(r) for r in selected]

    csv_path = out_dir / "adjudication.csv"
    html_path = out_dir / "adjudication.html"
    manifest_path = out_dir / "sampling_manifest.json"

    write_csv(csv_path, flat_rows)

    html_content = build_html(flat_rows, summary, manifest)
    fd = os.open(html_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(html_content)
    os.chmod(html_path, 0o600)

    fd = os.open(manifest_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(manifest, fh, ensure_ascii=False, indent=2)
        fh.write("\n")
    os.chmod(manifest_path, 0o600)

    return {
        "csv_path": str(csv_path),
        "html_path": str(html_path),
        "manifest_path": str(manifest_path),
        "manifest": manifest,
    }


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Generate Route B HTML + CSV adjudication files.")
    ap.add_argument("run_dir", type=Path, help="routeb-eval output directory containing daily_changes.jsonl")
    ap.add_argument("--out-dir", type=Path, default=None, help="output directory (default: same as run_dir)")
    ap.add_argument("--max-rows", type=int, default=180, help="max rows before stratified sampling (0 = all)")
    ap.add_argument("--seed", type=int, default=42, help="sampling RNG seed")
    ap.add_argument("--allow-in-repo", action="store_true", help="only for unit tests")
    args = ap.parse_args(argv)

    out_dir = args.out_dir or args.run_dir
    res = generate(args.run_dir, out_dir, max_rows=args.max_rows, seed=args.seed, allow_in_repo=args.allow_in_repo)
    m = res["manifest"]
    print(f"Generated adjudication sheets: {m['selected']}/{m['total_available']} rows ({m['strategy']})")
    print(f"  HTML: {res['html_path']}")
    print(f"  CSV : {res['csv_path']}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

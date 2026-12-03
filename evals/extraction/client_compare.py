#!/usr/bin/env python3
"""Compare server LLM extraction (gemini-4-hydrogen) vs local headless Claude Code (`claude -p`).

Runs over:
  1. Synthetic cases in evals/extraction/cases/*.json (scored with evals/extraction/judge.py), and
  2. Optional real Claude Code sessions from ~/.claude/projects/*/*.jsonl (kept strictly outside the repo).

Usage:
  # Synthetic cases only (writes results/client-<tag>.jsonl, compatible with evals/extraction/judge.py):
  python3 -I evals/extraction/client_compare.py --models haiku,sonnet --include-server

  # Include real local sessions (output written to a private directory, never inside the repo):
  python3 -I evals/extraction/client_compare.py --models haiku,sonnet --include-server \
    --real-sessions ~/.claude/projects --real-limit 5 --out-dir /tmp/quipu-client-eval

  # Plan B micro-experiment (measures Stop-hook decision:block turn overhead and tokens):
  python3 -I evals/extraction/client_compare.py --plan-b --model haiku
"""
import argparse
import glob
import json
import os
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402
from run import build_user, load_prompt, render_transcript  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))

# Approximate per-million-token pricing (USD) for cost estimates.
PRICING = {
    "gemini-4-hydrogen": (0.30, 2.50),
    "gemini-3.5-flash-lite": (0.10, 0.40),
    "gemini-4-carbon": (1.25, 10.00),
    "haiku": (0.80, 4.00),
    "sonnet": (3.00, 15.00),
    "codex": (2.00, 8.00),
}


def load_claude_proxy_env():
    """Inherit ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN from ~/.claude/settings.json when not in os.environ."""
    env = os.environ.copy()
    env["QUIPU_HOOK_DISABLE"] = "1"
    if not env.get("ANTHROPIC_AUTH_TOKEN") and not env.get("ANTHROPIC_API_KEY"):
        cfg_path = os.path.expanduser("~/.claude/settings.json")
        if os.path.exists(cfg_path):
            try:
                cfg = json.load(open(cfg_path, encoding="utf-8"))
                for k in ("ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY"):
                    if cfg.get("env", {}).get(k) and not env.get(k):
                        env[k] = str(cfg["env"][k])
            except Exception:
                pass
    return env


def parse_claude_envelope(stdout):
    """Parse the final JSON envelope line from `claude -p --output-format json` stdout."""
    text = stdout.strip()
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        for line in reversed(text.splitlines()):
            line = line.strip()
            if line.startswith("{") and line.endswith("}"):
                try:
                    return json.loads(line)
                except json.JSONDecodeError:
                    continue
        raise


def estimate_cost(model_key, in_tok, out_tok):
    pin, pout = PRICING.get(model_key, (0.0, 0.0))
    return (in_tok * pin + out_tok * pout) / 1_000_000.0


def run_claude_headless(model, system, user, timeout=180, disable_tools=False):
    with tempfile.TemporaryDirectory(prefix="quipu-eval-claude-") as tmp:
        settings_path = os.path.join(tmp, "settings.json")
        mcp_path = os.path.join(tmp, "mcp.json")
        with open(settings_path, "w", encoding="utf-8") as f:
            f.write('{"hooks":{}}')
        with open(mcp_path, "w", encoding="utf-8") as f:
            f.write('{"mcpServers":{}}')

        env = load_claude_proxy_env()
        cmd = [
            "claude", "-p",
            "--model", model,
            "--output-format", "json",
            "--system-prompt", system,
            "--setting-sources", "project",
            "--settings", settings_path,
            "--strict-mcp-config",
            "--mcp-config", mcp_path,
        ]
        if disable_tools:
            cmd.extend(["--tools", ""])
        t0 = time.time()
        proc = subprocess.run(cmd, input=user, text=True, capture_output=True, cwd=tmp, env=env, timeout=timeout)
        dt = time.time() - t0
        if proc.returncode != 0:
            raise RuntimeError(f"claude exit {proc.returncode}: {(proc.stderr or proc.stdout)[:400]}")
        env_obj = parse_claude_envelope(proc.stdout)
        if env_obj.get("is_error"):
            raise RuntimeError(env_obj.get("result") or "claude is_error=true")
        u = env_obj.get("usage") or {}
        usage = {
            "input": (u.get("input_tokens") or 0) + (u.get("cache_creation_input_tokens") or 0) + (u.get("cache_read_input_tokens") or 0),
            "output": u.get("output_tokens") or 0,
            "cost_usd": env_obj.get("total_cost_usd"),
        }
        return env_obj.get("result") or "", usage, dt


def run_codex_headless(model, system, user, timeout=240):
    import shutil
    with tempfile.TemporaryDirectory(prefix="quipu-eval-codex-") as tmp:
        chome = os.path.join(tmp, "codex-home")
        os.makedirs(chome, mode=0o700)
        src_auth = os.path.expanduser("~/.codex/auth.json")
        if os.path.exists(src_auth):
            shutil.copy2(src_auth, os.path.join(chome, "auth.json"))
        with open(os.path.join(chome, "config.toml"), "w", encoding="utf-8") as f:
            f.write('# isolated eval config\nmodel_reasoning_effort = "low"\n')
        env = os.environ.copy()
        env["CODEX_HOME"] = chome
        env["QUIPU_HOOK_DISABLE"] = "1"
        cmd = ["codex", "exec", "--ephemeral", "--sandbox", "read-only", "--json", "--skip-git-repo-check"]
        if model:
            cmd.extend(["--model", model])
        cmd.append("-")
        prompt = f"SYSTEM INSTRUCTIONS:\n{system}\n\nUSER INPUT:\n{user}"
        t0 = time.time()
        proc = subprocess.run(cmd, input=prompt, text=True, capture_output=True, cwd=tmp, env=env, timeout=timeout)
        dt = time.time() - t0
        if proc.returncode != 0:
            raise RuntimeError(f"codex exit {proc.returncode}: {(proc.stderr or proc.stdout)[:400]}")
        text_parts = []
        usage = {"input": 0, "output": 0, "cached_input": 0}
        for line in proc.stdout.splitlines():
            line = line.strip()
            if not line.startswith("{"):
                continue
            try:
                ev = json.loads(line)
            except json.JSONDecodeError:
                continue
            if ev.get("type") == "item.completed":
                item = ev.get("item") or {}
                if item.get("type") == "agent_message" and item.get("text"):
                    text_parts.append(item["text"])
            elif ev.get("type") == "turn.completed":
                u = ev.get("usage") or {}
                usage["input"] += u.get("input_tokens") or 0
                usage["cached_input"] += u.get("cached_input_tokens") or 0
                usage["output"] += u.get("output_tokens") or 0
        return "\n".join(text_parts), usage, dt


def load_real_sessions(root_dir, limit=5, max_chars=24000):
    """Load up to `limit` non-trivial real Claude Code JSONL transcripts (private, never written to repo)."""
    root = os.path.expanduser(root_dir)
    paths = []
    for dirpath, _, filenames in os.walk(root):
        for fn in filenames:
            if fn.endswith(".jsonl"):
                paths.append(os.path.join(dirpath, fn))
    paths.sort(key=lambda p: os.path.getsize(p), reverse=True)
    cases = []
    for p in paths:
        if len(cases) >= limit:
            break
        entries = []
        user_turns = 0
        with open(p, encoding="utf-8", errors="replace") as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                try:
                    obj = json.loads(line)
                except Exception:
                    continue
                t = obj.get("type")
                if t not in ("user", "assistant"):
                    continue
                if t == "user":
                    user_turns += 1
                entries.append(obj)
        if user_turns < 3:
            continue
        rendered = render_transcript(entries)
        if len(rendered) > max_chars:
            rendered = rendered[:max_chars] + "\n...[truncated]"
        cases.append({
            "id": f"real-{len(cases)+1:02d}",
            "context": {"harness": "claude-code", "repo": "private/local"},
            "existing_memories": [],
            "transcript_text": rendered,
            "expected": [],
            "forbidden": [],
        })
    return cases


def build_user_any(case, template):
    if "transcript_text" in case:
        ctx = "\n".join(f"{k}: {v}" for k, v in case["context"].items())
        return (template.replace("{{context}}", ctx)
                .replace("{{existing}}", "(none)")
                .replace("{{transcript}}", case["transcript_text"]))
    return build_user(case, template)


def run_suite(arm_name, runner_fn, cases, system, template, out_path):
    records = []
    with open(out_path, "w", encoding="utf-8") as out:
        for case in cases:
            user = build_user_any(case, template)
            rec = {"case": case["id"], "run": 0, "provider": arm_name, "model": arm_name, "schema": False, "prompt": "prompt.md"}
            try:
                text, usage, dt = runner_fn(system, user)
                obj, strict = common.parse_json_loose(text)
                valid = isinstance(obj, dict) and isinstance(obj.get("memories"), list)
                rec.update({
                    "latency_s": round(dt, 2),
                    "usage": usage,
                    "raw": text,
                    "json_strict": strict,
                    "json_valid": valid,
                    "memories": obj.get("memories") if valid else None,
                })
            except Exception as e:  # noqa: BLE001
                rec.update({"error": str(e)[:500], "json_valid": False, "memories": None})
            out.write(json.dumps(rec, ensure_ascii=False) + "\n")
            out.flush()
            records.append(rec)
            n = len(rec["memories"]) if rec.get("memories") is not None else "ERR"
            print(f"[{arm_name}] {case['id']}: memories={n} latency={rec.get('latency_s')}s {rec.get('error', '')[:100]}", flush=True)
    return records


def summarize(arm_name, pricing_key, records):
    total_mems = sum(len(r.get("memories") or []) for r in records)
    valid = sum(1 for r in records if r.get("json_valid"))
    in_tok = sum((r.get("usage") or {}).get("input", 0) for r in records)
    out_tok = sum((r.get("usage") or {}).get("output", 0) for r in records)
    reported_cost = sum((r.get("usage") or {}).get("cost_usd") or 0.0 for r in records)
    est_cost = reported_cost if reported_cost > 0 else estimate_cost(pricing_key, in_tok, out_tok)
    lat = [r["latency_s"] for r in records if r.get("latency_s") is not None]
    avg_lat = sum(lat) / len(lat) if lat else 0.0
    print(f"SUMMARY {arm_name}: valid={valid}/{len(records)} memories={total_mems} "
          f"in_tok={in_tok} out_tok={out_tok} est_cost=${est_cost:.4f} avg_latency={avg_lat:.2f}s")


def run_plan_b_experiment(model):
    """Minimal Plan B probe: compare a normal 1-turn session vs Stop-hook decision:block follow-up turn."""
    with tempfile.TemporaryDirectory(prefix="quipu-planb-") as tmp:
        flag = os.path.join(tmp, "blocked_once")
        stop_hook = os.path.join(tmp, "stop_hook.py")
        with open(stop_hook, "w", encoding="utf-8") as f:
            f.write(
                "import json, os, sys\n"
                "data = json.loads(sys.stdin.read() or '{}')\n"
                f"flag = {flag!r}\n"
                "if data.get('stop_hook_active') or os.path.exists(flag):\n"
                "    sys.exit(0)\n"
                "open(flag, 'w').write('1')\n"
                "print(json.dumps({'decision': 'block', 'reason': 'Before finishing, summarize any durable project rules from this turn as JSON {\"memories\": [...]}.'}))\n"
            )
        mcp_path = os.path.join(tmp, "mcp.json")
        with open(mcp_path, "w", encoding="utf-8") as f:
            f.write('{"mcpServers":{}}')

        prompt = "Remember: in this repo always run `make lint` before opening a PR. Acknowledge in one short sentence."
        env = load_claude_proxy_env()
        for label, hooks_cfg in [("baseline", {"hooks": {}}), ("plan-b-stop-block", {"hooks": {"Stop": [{"hooks": [{"type": "command", "command": f"python3 {stop_hook}", "timeout": 5}]}]}})]:
            if os.path.exists(flag):
                os.remove(flag)
            settings_path = os.path.join(tmp, f"settings-{label}.json")
            with open(settings_path, "w", encoding="utf-8") as f:
                json.dump(hooks_cfg, f)
            t0 = time.time()
            proc = subprocess.run(
                ["claude", "-p", prompt, "--model", model, "--output-format", "json",
                 "--setting-sources", "project", "--settings", settings_path,
                 "--strict-mcp-config", "--mcp-config", mcp_path],
                capture_output=True, text=True, cwd=tmp, env=env, timeout=180,
            )
            dt = time.time() - t0
            obj = parse_claude_envelope(proc.stdout)
            print(f"PLAN-B {label}: is_error={obj.get('is_error')} turns={obj.get('num_turns')} duration={dt:.2f}s "
                  f"cost=${obj.get('total_cost_usd', 0):.4f} usage={obj.get('usage')}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--models", default="haiku,sonnet", help="comma-separated claude -p models")
    ap.add_argument("--include-server", action="store_true", help="also run server LLM (gemini-4-hydrogen via dev.env)")
    ap.add_argument("--include-codex", action="store_true", help="also run local codex exec runner")
    ap.add_argument("--codex-model", default="", help="optional model for codex exec")
    ap.add_argument("--disable-tools", action="store_true", help="pass --tools \"\" to claude -p")
    ap.add_argument("--skip-synthetic", action="store_true", help="skip evals/extraction/cases/*.json")
    ap.add_argument("--server-model", default=os.environ.get("QUIPU_TEST_LLM_MODEL", "gemini-4-hydrogen"))
    ap.add_argument("--real-sessions", default="", help="optional ~/.claude/projects dir (outputs stay outside repo)")
    ap.add_argument("--real-limit", type=int, default=5)
    ap.add_argument("--out-dir", default=os.path.join(HERE, "results"))
    ap.add_argument("--plan-b", action="store_true", help="run Plan B Stop-hook decision:block micro-experiment")
    ap.add_argument("--model", default="haiku", help="model for --plan-b")
    args = ap.parse_args()

    if args.plan_b:
        run_plan_b_experiment(args.model)
        return

    os.makedirs(args.out_dir, exist_ok=True)
    system, template = load_prompt("prompt.md")
    cases = [] if args.skip_synthetic else [json.load(open(p, encoding="utf-8")) for p in sorted(glob.glob(os.path.join(HERE, "cases", "*.json")))]
    if args.real_sessions:
        real = load_real_sessions(args.real_sessions, limit=args.real_limit)
        print(f"Loaded {len(real)} private real session(s) from {args.real_sessions}")
        cases.extend(real)

    if args.include_server:
        base, key = common.load_env()
        recs = run_suite(
            f"server-{args.server_model}",
            lambda s, u: common.chat_gemini(base, key, args.server_model, s, u, max_tokens=8192),
            cases, system, template, os.path.join(args.out_dir, f"client-eval-server-{args.server_model}.jsonl"),
        )
        summarize(f"server-{args.server_model}", args.server_model, recs)

    for m in [x.strip() for x in args.models.split(",") if x.strip()]:
        recs = run_suite(
            f"claude-{m}",
            lambda s, u, model=m: run_claude_headless(model, s, u, disable_tools=args.disable_tools),
            cases, system, template, os.path.join(args.out_dir, f"client-eval-claude-{m}.jsonl"),
        )
        summarize(f"claude-{m}", m, recs)

    if args.include_codex:
        tag = f"codex-{args.codex_model or 'default'}"
        recs = run_suite(
            tag,
            lambda s, u: run_codex_headless(args.codex_model, s, u),
            cases, system, template, os.path.join(args.out_dir, f"client-eval-{tag}.jsonl"),
        )
        summarize(tag, "codex", recs)


if __name__ == "__main__":
    main()

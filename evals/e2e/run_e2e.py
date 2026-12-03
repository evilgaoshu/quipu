#!/usr/bin/env python3
"""End-to-end blind evaluation runner for Quipu (issue #44, Stage 2).

Runs 4 arms (none, claude_md, quipu, claude_md_quipu; or task-specific subset
like none+quipu for new-api) on real multi-file commits with:
  - Strict base_commit isolation via `git archive` (no post-cutoff git history)
  - Isolated per-run temporary `quipu serve` + copy of cutoff-truncated DB
  - Isolated `claude -p` with `--setting-sources project --settings <tmp>
    --strict-mcp-config --mcp-config <tmp>` (never mutates user settings)
  - Hidden tests applied ONLY after Claude finishes, graded locally or via SSH
  - Full capture of turns, tokens, wall-clock duration, cost, and injection logs

Privacy: refuses to write run artifacts inside any git repository unless
--allow-in-repo is explicitly passed for synthetic unit tests.
"""
from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path
from typing import Any

ALL_ARMS = ("none", "claude_md", "quipu", "claude_md_quipu")
RULE_FILES = ("CLAUDE.md", "AGENTS.md", "CLAUDE.local.md")
RULE_DIRS = (".claude/rules", ".cursor/rules")


def is_inside_git_repo(path: Path) -> bool:
    cur = path.resolve()
    for p in (cur, *cur.parents):
        if (p / ".git").exists():
            return True
    return False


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
        k = k.strip()
        v = v.strip().strip('"').strip("'")
        if k:
            out[k] = v
    return out


def load_claude_auth_env() -> dict[str, str]:
    """Read ONLY API endpoint / auth / model override env vars from
    ~/.claude/settings.json so `--setting-sources project` still authenticates
    against custom gateways without loading user hooks, MCP servers, or user
    CLAUDE.md instructions.
    """
    allowed_prefixes = ("ANTHROPIC_", "CLAUDE_CODE_")
    out: dict[str, str] = {}
    settings_path = Path.home() / ".claude" / "settings.json"
    if settings_path.is_file():
        try:
            data = json.loads(settings_path.read_text(encoding="utf-8"))
            env_map = data.get("env") or {}
            if isinstance(env_map, dict):
                for k, v in env_map.items():
                    if isinstance(k, str) and isinstance(v, str) and k.startswith(allowed_prefixes):
                        out[k] = v
        except Exception:
            pass
    # Explicit process env always wins over settings.json.
    for k, v in os.environ.items():
        if k.startswith(allowed_prefixes):
            out[k] = v
    return out


def load_dev_env() -> dict[str, str]:
    env = parse_env_file(Path.home() / ".config" / "quipu" / "dev.env")
    for k in (
        "QUIPU_TEST_BASE_URL",
        "QUIPU_TEST_API_KEY",
        "QUIPU_TEST_LLM_MODEL",
        "QUIPU_TEST_EMBED_MODEL",
    ):
        if os.environ.get(k):
            env[k] = os.environ[k]
    return env


def pick_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def load_index(index_path: Path) -> dict[str, Any]:
    return json.loads(index_path.read_text(encoding="utf-8"))


def resolve_task_dir(entry: dict[str, Any], e2e_root: Path, private_root: Path | None) -> Path:
    if entry.get("visibility") == "public":
        return e2e_root / entry["task_dir"]
    if private_root is None:
        raise FileNotFoundError(
            f"task {entry['id']} is private; set QUIPU_EVAL_PRIVATE or --private-root"
        )
    return private_root / entry["private_ref"]


def checkout_clean_base(repo_dir: Path, base_commit: str, repo_name: str, dest: Path, strip_rules: bool) -> None:
    """Export base_commit via `git archive` into a fresh single-commit repo so
    Claude Code cannot read post-cutoff commits from `.git` history.
    """
    dest.mkdir(parents=True, exist_ok=True)
    archive = subprocess.Popen(
        ["git", "-c", f"safe.directory={repo_dir}", "-C", str(repo_dir), "archive", base_commit],
        stdout=subprocess.PIPE,
    )
    assert archive.stdout is not None
    tar = subprocess.run(["tar", "-x", "-C", str(dest)], stdin=archive.stdout, check=True)
    archive.stdout.close()
    rc = archive.wait()
    if rc != 0:
        raise RuntimeError(f"git archive {base_commit} failed with code {rc}")
    assert tar.returncode == 0

    if strip_rules:
        for rf in RULE_FILES:
            for p in dest.rglob(rf):
                if p.is_file():
                    p.unlink()
        for rd in RULE_DIRS:
            d = dest / rd
            if d.exists():
                shutil.rmtree(d)

    subprocess.run(["git", "-C", str(dest), "init", "-q", "-b", "main"], check=True)
    subprocess.run(
        ["git", "-C", str(dest), "remote", "add", "origin", f"https://github.com/eval-local/{repo_name}.git"],
        check=True,
    )
    subprocess.run(["git", "-C", str(dest), "add", "-A"], check=True)
    subprocess.run(
        [
            "git",
            "-C",
            str(dest),
            "-c",
            "user.email=eval@example.com",
            "-c",
            "user.name=eval",
            "commit",
            "-qm",
            "base",
        ],
        check=True,
    )


def build_quipu_env(quipu_home: Path, listen: str, dev_env: dict[str, str]) -> dict[str, str]:
    env = dict(os.environ)
    env["QUIPU_HOME"] = str(quipu_home)
    env["QUIPU_LISTEN"] = listen
    if dev_env.get("QUIPU_TEST_BASE_URL") and dev_env.get("QUIPU_TEST_API_KEY"):
        env["QUIPU_EMBEDDING_PROVIDER"] = "gemini"
        env["QUIPU_EMBEDDING_BASE_URL"] = dev_env["QUIPU_TEST_BASE_URL"]
        env["QUIPU_EMBEDDING_API_KEY"] = dev_env["QUIPU_TEST_API_KEY"]
        env["QUIPU_EMBEDDING_MODEL"] = dev_env.get("QUIPU_TEST_EMBED_MODEL", "gemini-embedding-2")
        env["QUIPU_EMBEDDING_DIM"] = "768"
        env["QUIPU_LLM_PROVIDER"] = "gemini"
        env["QUIPU_LLM_BASE_URL"] = dev_env["QUIPU_TEST_BASE_URL"]
        env["QUIPU_LLM_API_KEY"] = dev_env["QUIPU_TEST_API_KEY"]
        env["QUIPU_LLM_MODEL"] = dev_env.get("QUIPU_TEST_LLM_MODEL", "gemini-4-hydrogen")
    return env


def start_quipu_for_run(
    quipu_bin: str,
    snapshot_home: Path,
    run_tmp: Path,
    run_tag: str,
    dev_env: dict[str, str],
) -> tuple[subprocess.Popen[bytes], Path, str, str, str]:
    """Copy snapshot quipu-home, create a read+inject agent key, start `quipu serve`,
    and wait for /healthz. Returns (proc, qhome, url, api_key, agent_id).
    """
    qhome = run_tmp / "quipu-home"
    shutil.copytree(snapshot_home, qhome)
    port = pick_free_port()
    listen = f"127.0.0.1:{port}"
    url = f"http://{listen}"
    env = build_quipu_env(qhome, listen, dev_env)

    # Create isolated read+inject agent BEFORE starting serve (avoids SQLite lock).
    create_out = subprocess.check_output(
        [
            quipu_bin,
            "agent",
            "create",
            f"e2e-{run_tag}",
            "--harness",
            "claude-code",
            "--perms",
            "read,inject",
            "--json",
        ],
        env=env,
        text=True,
    )
    created = json.loads(create_out)
    api_key = created["api_key"]
    agent_id = created["agent"]["id"]

    serve_log = open(run_tmp / "quipu-serve.log", "wb")
    proc = subprocess.Popen(
        [quipu_bin, "serve"],
        env=env,
        stdout=serve_log,
        stderr=subprocess.STDOUT,
    )
    serve_log.close()

    deadline = time.time() + 20.0
    healthy = False
    while time.time() < deadline:
        if proc.poll() is not None:
            log_tail = (run_tmp / "quipu-serve.log").read_text(errors="replace")[-1000:]
            raise RuntimeError(f"quipu serve exited early ({proc.returncode}): {log_tail}")
        try:
            with urllib.request.urlopen(f"{url}/healthz", timeout=1.0) as resp:
                if resp.status == 200:
                    healthy = True
                    break
        except Exception:
            time.sleep(0.2)
    if not healthy:
        proc.terminate()
        raise RuntimeError(f"quipu serve failed to become healthy at {url}")
    return proc, qhome, url, api_key, agent_id


def extract_injection_logs(qhome: Path, agent_id: str) -> list[dict[str, Any]]:
    """Read exact injection_log entries for this run's agent from its SQLite DB."""
    db_path = qhome / "quipu.db"
    if not db_path.is_file():
        return []
    conn = sqlite3.connect(str(db_path))
    conn.row_factory = sqlite3.Row
    try:
        cols = {row[1] for row in conn.execute("PRAGMA table_info(injection_log)").fetchall()}
        select_cols = ["id", "event", "query", "memory_ids", "scores", "tokens", "created_at"]
        if "details" in cols:
            select_cols.append("details")
        rows = conn.execute(
            f"SELECT {', '.join(select_cols)} FROM injection_log WHERE agent_id = ? ORDER BY created_at ASC",
            (agent_id,),
        ).fetchall()

        mem_cache: dict[str, dict[str, Any]] = {}
        out: list[dict[str, Any]] = []
        for row in rows:
            mids = json.loads(row["memory_ids"] or "[]")
            scores = json.loads(row["scores"] or "{}")
            details = json.loads(row["details"]) if ("details" in cols and row["details"]) else {}
            injected_items = []
            for mid in mids:
                if mid not in mem_cache:
                    mr = conn.execute(
                        "SELECT id, kind, mode, status, content FROM memories WHERE id = ?",
                        (mid,),
                    ).fetchone()
                    if mr:
                        mem_cache[mid] = dict(mr)
                    else:
                        mem_cache[mid] = {"id": mid, "kind": "", "mode": "", "status": "", "content": ""}
                item = dict(mem_cache[mid])
                item["score"] = scores.get(mid)
                injected_items.append(item)
            out.append(
                {
                    "injection_id": row["id"],
                    "event": row["event"],
                    "query": row["query"],
                    "tokens": row["tokens"],
                    "created_at": row["created_at"],
                    "injected_count": len(injected_items),
                    "memories": injected_items,
                    "details": details,
                }
            )
        return out
    finally:
        conn.close()


def extract_agent_patch(work_dir: Path) -> str:
    subprocess.run(["git", "-C", str(work_dir), "add", "-N", "."], check=True)
    return subprocess.check_output(
        ["git", "-C", str(work_dir), "diff", "HEAD"],
        text=True,
        errors="replace",
    )


def grade_hidden_tests(
    work_dir: Path,
    hidden_patch_path: Path,
    hidden_test_files: list[str],
    test_cmd: str,
    grade_host: str,
    run_tag: str,
    grade_remote_base: str = "/tmp/quipu-e2e-grade",
) -> tuple[bool, int, str]:
    """Apply hidden_tests.patch on a copy of work_dir (after resetting hidden
    test target paths back to base_commit so agent-authored tests in the same
    files never cause patch conflicts) and execute test_cmd locally or via SSH.
    """
    with tempfile.TemporaryDirectory(prefix="e2e-grade-") as td:
        gdir = Path(td) / "repo"
        shutil.copytree(work_dir, gdir, ignore=shutil.ignore_patterns(".git"))
        for tf in hidden_test_files:
            target = gdir / tf
            base_res = subprocess.run(
                ["git", "-C", str(work_dir), "show", f"HEAD:{tf}"],
                capture_output=True,
            )
            if base_res.returncode == 0:
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(base_res.stdout)
            elif target.exists():
                target.unlink()
        apply_res = subprocess.run(
            ["git", "apply", str(hidden_patch_path)],
            cwd=str(gdir),
            capture_output=True,
            text=True,
        )
        if apply_res.returncode != 0:
            return (
                False,
                apply_res.returncode,
                f"FAILED TO APPLY HIDDEN TESTS PATCH:\n{apply_res.stderr}",
            )

        if grade_host == "local":
            res = subprocess.run(
                ["bash", "-lc", test_cmd],
                cwd=str(gdir),
                capture_output=True,
                text=True,
                timeout=300,
            )
            return res.returncode == 0, res.returncode, res.stdout + "\n" + res.stderr

        # Sync to remote grade host via tar-over-ssh and run test_cmd there.
        remote_dir = f"{grade_remote_base.rstrip('/')}/e2e-grade-{run_tag}-{os.getpid()}"
        tar_proc = subprocess.Popen(
            ["tar", "czf", "-", "-C", str(gdir), "."],
            stdout=subprocess.PIPE,
        )
        assert tar_proc.stdout is not None
        upload = subprocess.run(
            [
                "ssh",
                "-o",
                "BatchMode=yes",
                grade_host,
                f"rm -rf {remote_dir} && mkdir -p {remote_dir} && tar xzf - -C {remote_dir}",
            ],
            stdin=tar_proc.stdout,
            capture_output=True,
            text=True,
            timeout=120,
        )
        tar_proc.stdout.close()
        tar_proc.wait()
        if upload.returncode != 0:
            return False, upload.returncode, f"UPLOAD TO {grade_host} FAILED:\n{upload.stderr}"

        try:
            remote_cmd = (
                f"cd {remote_dir} && export PATH=/usr/local/go/bin:$PATH && ({test_cmd})"
            )
            res = subprocess.run(
                ["ssh", "-o", "BatchMode=yes", grade_host, remote_cmd],
                capture_output=True,
                text=True,
                timeout=300,
            )
            return res.returncode == 0, res.returncode, res.stdout + "\n" + res.stderr
        finally:
            subprocess.run(
                ["ssh", "-o", "BatchMode=yes", grade_host, f"rm -rf {remote_dir}"],
                capture_output=True,
                timeout=30,
            )


def recover_metrics_from_claude_jsonl(work_dir: Path) -> dict[str, Any]:
    """Fallback when `claude -p --output-format json` times out before printing
    its final JSON summary: recover exact turn count, token usage, and reported
    cost from ~/.claude/projects/<encoded-work-dir>/*.jsonl.
    """
    encoded = re.sub(r"[^A-Za-z0-9-]", "-", str(work_dir.resolve()))
    proj_dir = Path.home() / ".claude" / "projects" / encoded
    if not proj_dir.is_dir():
        return {}
    candidates = sorted(
        [p for p in proj_dir.glob("*.jsonl") if p.is_file()],
        key=lambda p: p.stat().st_mtime,
        reverse=True,
    )
    if not candidates:
        return {}
    turns = in_tok = out_tok = cache_read = cache_create = 0
    cost = 0.0
    for raw in candidates[0].read_text(encoding="utf-8", errors="replace").splitlines():
        try:
            d = json.loads(raw)
        except Exception:
            continue
        if d.get("type") == "assistant":
            u = (d.get("message") or {}).get("usage") or {}
            if u:
                turns += 1
                in_tok += int(u.get("input_tokens") or 0)
                out_tok += int(u.get("output_tokens") or 0)
                cache_read += int(u.get("cache_read_input_tokens") or 0)
                cache_create += int(u.get("cache_creation_input_tokens") or 0)
        elif d.get("type") == "attachment":
            att = d.get("attachment") or {}
            if att.get("type") == "budget_usd" and att.get("used"):
                cost = max(cost, float(att["used"]))
    if turns == 0:
        return {}
    return {
        "recovered_from_jsonl": True,
        "is_error": False,
        "terminal_reason": "timeout",
        "num_turns": turns,
        "input_tokens": in_tok,
        "output_tokens": out_tok,
        "cache_read_input_tokens": cache_read,
        "cache_creation_input_tokens": cache_create,
        "total_cost_usd": round(cost, 6),
    }


def parse_claude_metrics(raw_stdout: str) -> dict[str, Any]:
    try:
        d = json.loads(raw_stdout)
    except Exception:
        return {"parse_error": True, "raw_tail": raw_stdout[-500:]}
    usage = d.get("usage") or {}
    return {
        "session_id": d.get("session_id", ""),
        "is_error": bool(d.get("is_error")),
        "subtype": d.get("subtype", ""),
        "terminal_reason": d.get("terminal_reason", ""),
        "num_turns": int(d.get("num_turns") or 0),
        "duration_ms": int(d.get("duration_ms") or 0),
        "duration_api_ms": int(d.get("duration_api_ms") or 0),
        "total_cost_usd": float(d.get("total_cost_usd") or 0.0),
        "input_tokens": int(usage.get("input_tokens") or 0),
        "output_tokens": int(usage.get("output_tokens") or 0),
        "cache_read_input_tokens": int(usage.get("cache_read_input_tokens") or 0),
        "cache_creation_input_tokens": int(usage.get("cache_creation_input_tokens") or 0),
        "result_excerpt": str(d.get("result") or "")[:1500],
    }


def write_arm_configs(
    run_tmp: Path,
    arm: str,
    quipu_bin: str,
    quipu_url: str,
    quipu_key: str,
) -> tuple[Path, Path]:
    settings_path = run_tmp / "claude-settings.json"
    mcp_path = run_tmp / "claude-mcp.json"
    if arm in ("quipu", "claude_md_quipu"):
        settings = {
            "hooks": {
                "SessionStart": [
                    {
                        "hooks": [
                            {
                                "type": "command",
                                "command": f"{quipu_bin} hook claude-code SessionStart",
                                "timeout": 10,
                            }
                        ]
                    }
                ],
                "UserPromptSubmit": [
                    {
                        "hooks": [
                            {
                                "type": "command",
                                "command": f"{quipu_bin} hook claude-code UserPromptSubmit",
                                "timeout": 10,
                            }
                        ]
                    }
                ],
            },
            "permissions": {
                "allow": [
                    "mcp__quipu__memory_search",
                    "mcp__quipu__memory_get",
                    "mcp__quipu__project_list",
                ]
            },
        }
        mcp = {
            "mcpServers": {
                "quipu": {
                    "type": "http",
                    "url": f"{quipu_url}/mcp",
                    "headers": {"Authorization": f"Bearer {quipu_key}"},
                }
            }
        }
    else:
        settings = {}
        mcp = {"mcpServers": {}}
    settings_path.write_text(json.dumps(settings, indent=2) + "\n", encoding="utf-8")
    mcp_path.write_text(json.dumps(mcp, indent=2) + "\n", encoding="utf-8")
    return settings_path, mcp_path


def run_single(
    task_dir: Path,
    meta: dict[str, Any],
    repo_dir: Path,
    arm: str,
    trial: int,
    args: argparse.Namespace,
    out_dir: Path,
    claude_auth_env: dict[str, str],
    dev_env: dict[str, str],
) -> dict[str, Any]:
    task_id = meta["id"]
    run_id = f"{task_id}__{arm}__r{trial}"
    run_out = out_dir / "runs" / run_id
    result_file = run_out / "run_result.json"
    if args.resume and result_file.is_file():
        prev = json.loads(result_file.read_text(encoding="utf-8"))
        has_work = int(prev.get("patch_bytes") or 0) > 0
        if not prev.get("metrics", {}).get("is_error") and (not prev.get("timed_out") or has_work):
            print(f"[resume] skipping completed {run_id}", file=sys.stderr)
            return prev
        print(f"[resume] retrying previous error/empty run {run_id}", file=sys.stderr)

    run_out.mkdir(parents=True, exist_ok=True)
    prompt_text = (task_dir / "prompt.md").read_text(encoding="utf-8").strip()
    agent_instruction = (
        prompt_text
        + "\n\n---\nExecution instructions:\n"
        + "- Keep file exploration concise and apply all required code, config, doc, and test edits directly to this repository working tree.\n"
        + "- Do not ask follow-up questions; make reasonable engineering decisions and complete all changes.\n"
        + "- Do not create git commits; leave your edits in the working tree.\n"
    )

    with tempfile.TemporaryDirectory(prefix=f"e2e-{run_id}-") as td:
        run_tmp = Path(td)
        work_dir = run_tmp / "workspace"
        strip_rules = arm in ("none", "quipu")
        checkout_clean_base(repo_dir, meta["base_commit"], meta["repo"], work_dir, strip_rules=strip_rules)

        quipu_proc: subprocess.Popen[bytes] | None = None
        quipu_home: Path | None = None
        quipu_url = ""
        quipu_key = ""
        quipu_agent_id = ""
        try:
            if arm in ("quipu", "claude_md_quipu"):
                snap_home = Path(args.snapshot_root) / task_id / "quipu-home"
                if not snap_home.is_dir():
                    raise FileNotFoundError(
                        f"snapshot not found at {snap_home}; run e2e-snapshot first"
                    )
                quipu_proc, quipu_home, quipu_url, quipu_key, quipu_agent_id = start_quipu_for_run(
                    args.quipu_bin, snap_home, run_tmp, f"{arm}-r{trial}", dev_env
                )

            settings_path, mcp_path = write_arm_configs(
                run_tmp, arm, args.quipu_bin, quipu_url, quipu_key
            )

            claude_env = dict(os.environ)
            claude_env.update(claude_auth_env)
            if quipu_url and quipu_key:
                claude_env["QUIPU_URL"] = quipu_url
                claude_env["QUIPU_API_KEY"] = quipu_key
                claude_env["QUIPU_HOME"] = str(run_tmp / "hook-client-home")
            else:
                for k in ("QUIPU_URL", "QUIPU_API_KEY"):
                    claude_env.pop(k, None)

            cmd = [
                "claude",
                "-p",
                agent_instruction,
                "--model",
                args.model,
                "--setting-sources",
                "project",
                "--settings",
                str(settings_path),
                "--strict-mcp-config",
                "--mcp-config",
                str(mcp_path),
                "--permission-mode",
                "bypassPermissions",
                "--max-budget-usd",
                str(args.max_budget_usd),
                "--output-format",
                "json",
            ]
            t0 = time.time()
            try:
                proc = subprocess.run(
                    cmd,
                    cwd=str(work_dir),
                    env=claude_env,
                    capture_output=True,
                    text=True,
                    timeout=args.timeout,
                )
                timed_out = False
                claude_rc = proc.returncode
                raw_out = proc.stdout
                raw_err = proc.stderr
            except subprocess.TimeoutExpired as exc:
                timed_out = True
                claude_rc = 124
                raw_out = (exc.stdout or b"").decode("utf-8", errors="replace") if isinstance(exc.stdout, bytes) else (exc.stdout or "")
                raw_err = (exc.stderr or b"").decode("utf-8", errors="replace") if isinstance(exc.stderr, bytes) else (exc.stderr or "")
            wall_sec = round(time.time() - t0, 2)

            (run_out / "claude_output.json").write_text(raw_out, encoding="utf-8")
            if raw_err:
                (run_out / "claude_stderr.log").write_text(raw_err, encoding="utf-8")

            patch_text = extract_agent_patch(work_dir)
            (run_out / "agent.patch").write_text(patch_text, encoding="utf-8")

            # Stop quipu serve before inspecting SQLite injection logs.
            if quipu_proc is not None:
                quipu_proc.terminate()
                try:
                    quipu_proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    quipu_proc.kill()
                quipu_proc = None

            injections: list[dict[str, Any]] = []
            if quipu_home is not None and quipu_agent_id:
                injections = extract_injection_logs(quipu_home, quipu_agent_id)
                (run_out / "injected_memories.json").write_text(
                    json.dumps(injections, indent=2, ensure_ascii=False) + "\n",
                    encoding="utf-8",
                )

            # Grade against hidden tests (never exposed to Claude).
            test_pass, test_rc, test_log = grade_hidden_tests(
                work_dir,
                task_dir / "hidden_tests.patch",
                meta.get("hidden_test_files") or [],
                meta["test_cmd"],
                args.grade_host,
                run_id.replace("/", "_"),
                grade_remote_base=args.grade_remote_dir,
            )
            (run_out / "hidden_test.log").write_text(test_log, encoding="utf-8")

            metrics = parse_claude_metrics(raw_out)
            if metrics.get("parse_error"):
                recovered = recover_metrics_from_claude_jsonl(work_dir)
                if recovered:
                    metrics = recovered
            injected_total = sum(x["injected_count"] for x in injections)
            injected_tokens = sum(x["tokens"] for x in injections)

            result = {
                "run_id": run_id,
                "task_id": task_id,
                "repo": meta["repo"],
                "arm": arm,
                "trial": trial,
                "model": args.model,
                "base_commit": meta["base_commit"],
                "cutoff": meta["cutoff"],
                "claude_exit_code": claude_rc,
                "timed_out": timed_out,
                "wall_sec": wall_sec,
                "metrics": metrics,
                "patch_bytes": len(patch_text.encode("utf-8")),
                "hidden_test_pass": test_pass,
                "hidden_test_exit_code": test_rc,
                "injection_events": len(injections),
                "injected_memory_items": injected_total,
                "injected_tokens": injected_tokens,
            }
            result_file.write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
            print(
                f"[{run_id}] test_pass={test_pass} turns={metrics.get('num_turns', '?')} "
                f"cost=${metrics.get('total_cost_usd', 0):.3f} wall={wall_sec}s "
                f"inj={injected_total}",
                file=sys.stderr,
            )
            return result
        finally:
            if quipu_proc is not None and quipu_proc.poll() is None:
                quipu_proc.terminate()
                try:
                    quipu_proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    quipu_proc.kill()


def parse_repo_map(spec: str) -> dict[str, Path]:
    out: dict[str, Path] = {}
    for item in spec.split(","):
        item = item.strip()
        if not item:
            continue
        k, v = item.split("=", 1)
        out[k.strip()] = Path(v.strip()).expanduser().resolve()
    return out


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Run E2E blind evaluation for Quipu (#44 Stage 2)")
    ap.add_argument("--e2e-root", default=str(Path(__file__).resolve().parent))
    ap.add_argument("--private-root", default=os.environ.get("QUIPU_EVAL_PRIVATE", ""))
    ap.add_argument("--tasks", default="", help="Comma-separated task IDs (overrides --pilot)")
    ap.add_argument("--pilot", action="store_true", help="Run pilot tasks marked in index.json")
    ap.add_argument("--arms", default=",".join(ALL_ARMS), help="Comma-separated arms")
    ap.add_argument("--runs", type=int, default=2, help="Trials per (task, arm)")
    ap.add_argument("--model", default="sonnet", help="Claude model alias or ID (default: sonnet)")
    ap.add_argument("--quipu-bin", default=os.environ.get("QUIPU_BIN", "quipu"))
    ap.add_argument("--snapshot-root", required=True, help="Directory with <task_id>/quipu-home snapshots")
    ap.add_argument("--repo-map", required=True, help="Comma-separated repo=/path mappings, e.g. quipu=/path/to/quipu")
    ap.add_argument("--out-dir", required=True, help="Output directory outside any git repo")
    ap.add_argument("--grade-host", default="de", help="SSH host for hidden test grading, or 'local'")
    ap.add_argument("--grade-remote-dir", default="/tmp/quipu-e2e-grade", help="Base temp dir on remote grade host")
    ap.add_argument("--max-budget-usd", type=float, default=15.0)
    ap.add_argument("--timeout", type=int, default=600)
    ap.add_argument("--inter-run-sleep", type=float, default=5.0, help="Seconds to pause between runs to avoid gateway 429 bursts")
    ap.add_argument("--resume", action="store_true")
    ap.add_argument("--allow-in-repo", action="store_true")
    args = ap.parse_args(argv)

    out_dir = Path(args.out_dir).expanduser().resolve()
    if not args.allow_in_repo and is_inside_git_repo(out_dir):
        print(f"ERROR: refusing to write eval outputs inside git repo: {out_dir}", file=sys.stderr)
        return 2
    out_dir.mkdir(parents=True, exist_ok=True)
    os.chmod(out_dir, 0o700)

    e2e_root = Path(args.e2e_root).resolve()
    private_root = Path(args.private_root).expanduser().resolve() if args.private_root else None
    index = load_index(e2e_root / "index.json")
    repo_map = parse_repo_map(args.repo_map)
    req_arms = [a.strip() for a in args.arms.split(",") if a.strip()]

    want_ids = {t.strip() for t in args.tasks.split(",") if t.strip()} if args.tasks else set()
    selected = []
    for entry in index["tasks"]:
        if want_ids:
            if entry["id"] in want_ids:
                selected.append(entry)
        elif args.pilot:
            if entry.get("pilot"):
                selected.append(entry)
        else:
            selected.append(entry)

    if not selected:
        print("ERROR: no tasks matched selection", file=sys.stderr)
        return 2

    claude_auth_env = load_claude_auth_env()
    dev_env = load_dev_env()

    results = []
    for entry in selected:
        task_dir = resolve_task_dir(entry, e2e_root, private_root)
        meta = json.loads((task_dir / "meta.json").read_text(encoding="utf-8"))
        repo_name = meta["repo"]
        if repo_name not in repo_map:
            raise KeyError(f"repo {repo_name!r} missing from --repo-map")
        task_arms = [a for a in req_arms if a in meta["arms"]]
        for arm in task_arms:
            for trial in range(1, args.runs + 1):
                res = run_single(
                    task_dir=task_dir,
                    meta=meta,
                    repo_dir=repo_map[repo_name],
                    arm=arm,
                    trial=trial,
                    args=args,
                    out_dir=out_dir,
                    claude_auth_env=claude_auth_env,
                    dev_env=dev_env,
                )
                results.append(res)
                if args.inter_run_sleep > 0:
                    time.sleep(args.inter_run_sleep)

    manifest = {
        "generated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "model": args.model,
        "runs_per_arm": args.runs,
        "total_runs": len(results),
        "results": results,
    }
    (out_dir / "runs_manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    print(f"Completed {len(results)} runs -> {out_dir / 'runs_manifest.json'}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

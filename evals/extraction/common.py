"""Shared helpers for the extraction and retrieval evals (stdlib only).

Credentials come from the environment (QUIPU_TEST_BASE_URL, QUIPU_TEST_API_KEY), typically loaded from
~/.config/quipu/dev.env. Nothing here writes credentials to disk.
"""
import json
import os
import time
import urllib.error
import urllib.request


def load_env():
    path = os.path.expanduser("~/.config/quipu/dev.env")
    if os.path.exists(path):
        for line in open(path, encoding="utf-8"):
            line = line.strip()
            if line and not line.startswith("#") and "=" in line:
                k, v = line.split("=", 1)
                os.environ.setdefault(k.strip(), v.strip().strip('"').strip("'"))
    base = os.environ["QUIPU_TEST_BASE_URL"].rstrip("/")
    key = os.environ["QUIPU_TEST_API_KEY"]
    return base, key


def http_json(url, body, headers, timeout=300, retries=5):
    data = json.dumps(body).encode()
    last = None
    for attempt in range(retries + 1):
        req = urllib.request.Request(url, data=data, method="POST",
                                     headers={"Content-Type": "application/json", **headers})
        t0 = time.time()
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                out = json.loads(resp.read())
                return out, time.time() - t0
        except urllib.error.HTTPError as e:
            last = f"HTTP {e.code}: {e.read()[:500].decode(errors='replace')}"
            if e.code == 429:  # per-minute quota: wait it out
                time.sleep(20)
                continue
            if e.code < 500:
                break
        except Exception as e:  # noqa: BLE001 - eval script, report and retry
            last = repr(e)
        time.sleep(2 * (attempt + 1))
    raise RuntimeError(last)


def chat_openai(base, key, model, system, user, max_tokens=8192, json_mode=True, temperature=0.2):
    body = {"model": model, "max_tokens": max_tokens, "temperature": temperature,
            "messages": [{"role": "system", "content": system}, {"role": "user", "content": user}]}
    if json_mode:
        body["response_format"] = {"type": "json_object"}
    out, dt = http_json(f"{base}/v1/chat/completions", body, {"Authorization": f"Bearer {key}"})
    text = out["choices"][0]["message"].get("content") or ""
    u = out.get("usage", {})
    usage = {"input": u.get("prompt_tokens", 0), "output": u.get("completion_tokens", 0),
             "reasoning": (u.get("completion_tokens_details") or {}).get("reasoning_tokens", 0)}
    return text, usage, dt


def chat_gemini(base, key, model, system, user, schema=None, max_tokens=8192, temperature=0.2):
    gen = {"maxOutputTokens": max_tokens, "temperature": temperature, "responseMimeType": "application/json"}
    if schema is not None:
        gen["responseSchema"] = schema
    body = {"systemInstruction": {"parts": [{"text": system}]},
            "contents": [{"role": "user", "parts": [{"text": user}]}],
            "generationConfig": gen}
    out, dt = http_json(f"{base}/v1beta/models/{model}:generateContent", body, {"x-goog-api-key": key})
    cand = (out.get("candidates") or [{}])[0]
    parts = (cand.get("content") or {}).get("parts") or []
    text = "".join(p.get("text", "") for p in parts if not p.get("thought"))
    u = out.get("usageMetadata", {})
    usage = {"input": u.get("promptTokenCount", 0),
             "output": u.get("candidatesTokenCount", 0) + u.get("thoughtsTokenCount", 0),
             "reasoning": u.get("thoughtsTokenCount", 0)}
    return text, usage, dt


def parse_json_loose(text):
    """Return (obj, strict_ok). strict_ok is False when we had to strip fences or prose."""
    try:
        return json.loads(text), True
    except Exception:  # noqa: BLE001
        pass
    t = text.strip()
    if t.startswith("```"):
        t = t.split("\n", 1)[1] if "\n" in t else t
        t = t.rsplit("```", 1)[0]
    i, j = t.find("{"), t.rfind("}")
    if i >= 0 and j > i:
        try:
            return json.loads(t[i:j + 1]), False
        except Exception:  # noqa: BLE001
            pass
    return None, False

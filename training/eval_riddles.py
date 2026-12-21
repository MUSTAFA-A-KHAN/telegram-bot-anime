#!/usr/bin/env python3
"""Evaluate a running llama-server or Ollama OpenAI-compatible endpoint
on answer leak rate, 2-4 line compliance, and average latency (ms).

Example:
  python3 training/eval_riddles.py \
    --base-url http://127.0.0.1:8080/v1 \
    --model riddle-qwen3-0.6b \
    --eval-file training/riddles_eval.jsonl
"""

from __future__ import annotations

import argparse
import json
import re
import time
import urllib.request
from pathlib import Path

SYSTEM_PROMPT = (
    "Generate a short, clever 2-4 line rhyming riddle for the given word. "
    "Never include the word itself."
)


def strip_thinking(text: str) -> str:
    return re.sub(r"<think>.*?</think>", "", text, flags=re.DOTALL | re.IGNORECASE).strip()


def contains_word(riddle: str, word: str) -> bool:
    return re.search(rf"\b{re.escape(word)}(?:s|es|'s)?\b", riddle, flags=re.IGNORECASE) is not None


def call_endpoint(base_url: str, model: str, api_key: str, word: str, timeout: int = 30) -> tuple[str, float]:
    url = base_url.rstrip("/") + "/chat/completions"
    payload = {
        "model": model,
        "temperature": 0.6,
        "top_p": 0.9,
        "max_tokens": 80,
        "chat_template_kwargs": {"enable_thinking": False},
        "messages": [
            {"role": "system", "content": SYSTEM_PROMPT},
            {"role": "user", "content": word},
        ],
    }
    req = urllib.request.Request(
        url,
        data=json.dumps(payload).encode("utf-8"),
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {api_key}",
        },
        method="POST",
    )
    start = time.perf_counter()
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        body = json.loads(resp.read().decode("utf-8"))
    elapsed_ms = (time.perf_counter() - start) * 1000.0
    content = strip_thinking(body["choices"][0]["message"]["content"])
    return content, elapsed_ms


def main() -> int:
    parser = argparse.ArgumentParser(description="Evaluate riddle endpoint quality and latency.")
    parser.add_argument("--base-url", default="http://127.0.0.1:8080/v1")
    parser.add_argument("--model", default="riddle-qwen3-0.6b")
    parser.add_argument("--api-key", default="none")
    parser.add_argument("--eval-file", type=Path, default=Path("training/riddles_eval.jsonl"))
    parser.add_argument("--limit", type=int, default=50)
    args = parser.parse_args()

    rows = [json.loads(line) for line in args.eval_file.read_text(encoding="utf-8").splitlines() if line.strip()]
    if args.limit > 0:
        rows = rows[: args.limit]

    leaks = 0
    bad_lines = 0
    latencies: list[float] = []

    for row in rows:
        word = row["word"]
        riddle, ms = call_endpoint(args.base_url, args.model, args.api_key, word)
        latencies.append(ms)
        lines = [ln.strip() for ln in riddle.splitlines() if ln.strip()]
        leaked = contains_word(riddle, word)
        line_ok = 2 <= len(lines) <= 4
        if leaked:
            leaks += 1
        if not line_ok:
            bad_lines += 1
        status = "OK" if (not leaked and line_ok) else f"leak={leaked},lines={len(lines)}"
        print(f"[{status}] {word} ({ms:.0f} ms): {riddle.replace(chr(10), ' / ')}")

    total = max(1, len(rows))
    avg_ms = sum(latencies) / total
    print("\n--- Summary ---")
    print(f"Samples:          {len(rows)}")
    print(f"Leak rate:        {leaks / total:.1%} ({leaks}/{len(rows)})")
    print(f"2-4 line pass:    {1 - bad_lines / total:.1%} ({len(rows) - bad_lines}/{len(rows)})")
    print(f"Avg latency:      {avg_ms:.0f} ms")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

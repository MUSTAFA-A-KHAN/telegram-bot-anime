#!/usr/bin/env python3
"""Generate a clean, leak-free riddle dataset (train + held-out eval JSONL).

Reads words from a newline-delimited word list (default: controller/translator/words.txt)
and calls any OpenAI-compatible chat completions endpoint to produce 2-4 line rhyming riddles.

Example (Groq / OpenRouter / Gemini OpenAI endpoint / local Ollama):
  export LLM_BASE_URL="http://127.0.0.1:11434/v1"
  export LLM_API_KEY="ollama"
  export LLM_MODEL="llama3.2:3b"
  python3 training/generate_dataset.py --limit 600
"""

from __future__ import annotations

import argparse
import json
import os
import random
import re
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

SYSTEM_PROMPT = (
    "Generate a short, clever 2-4 line rhyming riddle for the given word. "
    "Never include the word itself."
)


def strip_thinking(text: str) -> str:
    """Remove any <think>...</think> blocks emitted by reasoning models."""
    cleaned = re.sub(r"<think>.*?</think>", "", text, flags=re.DOTALL | re.IGNORECASE)
    return cleaned.strip()


def contains_word(riddle: str, word: str) -> bool:
    """Return True if the target word (or simple plural/possessive) leaks into the riddle."""
    pattern = rf"\b{re.escape(word)}(?:s|es|'s)?\b"
    return re.search(pattern, riddle, flags=re.IGNORECASE) is not None


def is_valid_riddle(riddle: str, word: str) -> tuple[bool, str]:
    lines = [line.strip() for line in riddle.splitlines() if line.strip()]
    if not (2 <= len(lines) <= 4):
        return False, f"line_count={len(lines)}"
    if contains_word(riddle, word):
        return False, "answer_leak"
    if len(riddle) < 30 or len(riddle) > 360:
        return False, f"length={len(riddle)}"
    return True, "ok"


def call_chat_api(base_url: str, api_key: str, model: str, word: str, timeout: int = 30) -> str:
    url = base_url.rstrip("/") + "/chat/completions"
    payload = {
        "model": model,
        "temperature": 0.7,
        "max_tokens": 120,
        "messages": [
            {"role": "system", "content": SYSTEM_PROMPT},
            {"role": "user", "content": word},
        ],
    }
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(
        url,
        data=data,
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {api_key}",
        },
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        body = json.loads(resp.read().decode("utf-8"))
    content = body["choices"][0]["message"]["content"]
    return strip_thinking(content)


def load_words(path: Path, limit: int, seed: int) -> list[str]:
    raw = [line.strip() for line in path.read_text(encoding="utf-8").splitlines()]
    seen: set[str] = set()
    words: list[str] = []
    for w in raw:
        norm = w.lower()
        if not norm or not norm.isalpha() or len(norm) < 3 or norm in seen:
            continue
        seen.add(norm)
        words.append(norm.capitalize())
    rng = random.Random(seed)
    rng.shuffle(words)
    return words[:limit] if limit > 0 else words


def main() -> int:
    parser = argparse.ArgumentParser(description="Generate riddle SFT dataset in JSONL format.")
    parser.add_argument(
        "--words",
        type=Path,
        default=Path("controller/translator/words.txt"),
        help="Path to newline-delimited word list.",
    )
    parser.add_argument("--limit", type=int, default=600, help="Target number of valid examples.")
    parser.add_argument("--eval-ratio", type=float, default=0.1, help="Held-out eval split ratio.")
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--retries", type=int, default=2)
    parser.add_argument("--sleep", type=float, default=0.1, help="Pause between API calls (seconds).")
    parser.add_argument("--train-out", type=Path, default=Path("training/riddles_train.jsonl"))
    parser.add_argument("--eval-out", type=Path, default=Path("training/riddles_eval.jsonl"))
    args = parser.parse_args()

    base_url = os.environ.get("LLM_BASE_URL", "").strip()
    api_key = os.environ.get("LLM_API_KEY", "ollama").strip()
    model = os.environ.get("LLM_MODEL", "").strip()
    if not base_url or not model:
        print("Error: set LLM_BASE_URL and LLM_MODEL environment variables.", file=sys.stderr)
        return 1

    if not args.words.exists():
        print(f"Error: word list not found at {args.words}", file=sys.stderr)
        return 1

    candidates = load_words(args.words, limit=0, seed=args.seed)
    examples: list[dict] = []
    skipped = 0

    for word in candidates:
        if len(examples) >= args.limit:
            break
        riddle = ""
        reason = ""
        for _ in range(args.retries + 1):
            try:
                candidate = call_chat_api(base_url, api_key, model, word)
            except (urllib.error.URLError, KeyError, IndexError, TimeoutError) as exc:
                reason = f"api_error:{exc}"
                time.sleep(1.0)
                continue
            ok, reason = is_valid_riddle(candidate, word)
            if ok:
                riddle = "\n".join(line.strip() for line in candidate.splitlines() if line.strip())
                break
            time.sleep(args.sleep)

        if not riddle:
            skipped += 1
            print(f"[skip] {word}: {reason}", file=sys.stderr)
            continue

        examples.append(
            {
                "word": word,
                "messages": [
                    {"role": "system", "content": SYSTEM_PROMPT},
                    {"role": "user", "content": word},
                    {"role": "assistant", "content": riddle},
                ],
            }
        )
        if len(examples) % 25 == 0 or len(examples) == args.limit:
            print(f"Collected {len(examples)}/{args.limit} valid riddles (skipped={skipped})")
        if args.sleep > 0:
            time.sleep(args.sleep)

    if not examples:
        print("No valid examples generated.", file=sys.stderr)
        return 1

    eval_count = max(1, int(round(len(examples) * args.eval_ratio)))
    eval_examples = examples[:eval_count]
    train_examples = examples[eval_count:]

    args.train_out.parent.mkdir(parents=True, exist_ok=True)
    with args.train_out.open("w", encoding="utf-8") as f:
        for row in train_examples:
            f.write(json.dumps(row, ensure_ascii=False) + "\n")

    with args.eval_out.open("w", encoding="utf-8") as f:
        for row in eval_examples:
            f.write(json.dumps(row, ensure_ascii=False) + "\n")

    print(f"Wrote {len(train_examples)} train -> {args.train_out}")
    print(f"Wrote {len(eval_examples)} eval  -> {args.eval_out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

#!/usr/bin/env python3
"""QLoRA fine-tune Qwen3-0.6B (no thinking tokens) for short rhyming riddles
and export a quantized Q4_K_M GGUF (~400 MB) for llama-server or Ollama.

Designed for a free Google Colab / Kaggle T4 (16 GB VRAM):
  pip install -q unsloth trl datasets
  python3 training/train_qwen3_0_6b.py
"""

from __future__ import annotations

import argparse
import json
import re
from pathlib import Path

SYSTEM_PROMPT = (
    "Generate a short, clever 2-4 line rhyming riddle for the given word. "
    "Never include the word itself."
)


def strip_thinking(text: str) -> str:
    return re.sub(r"<think>.*?</think>", "", text, flags=re.DOTALL | re.IGNORECASE).strip()


def contains_word(riddle: str, word: str) -> bool:
    return re.search(rf"\b{re.escape(word)}(?:s|es|'s)?\b", riddle, flags=re.IGNORECASE) is not None


def format_chat(tokenizer, messages: list[dict], add_generation_prompt: bool = False) -> str:
    """Apply Qwen3 chat template with thinking disabled to keep responses fast and compact."""
    try:
        return tokenizer.apply_chat_template(
            messages,
            tokenize=False,
            add_generation_prompt=add_generation_prompt,
            enable_thinking=False,
        )
    except TypeError:
        return tokenizer.apply_chat_template(
            messages,
            tokenize=False,
            add_generation_prompt=add_generation_prompt,
        )


def evaluate_model(model, tokenizer, eval_path: Path, max_samples: int = 50) -> dict:
    from unsloth import FastLanguageModel

    FastLanguageModel.for_inference(model)
    rows = [json.loads(line) for line in eval_path.read_text(encoding="utf-8").splitlines() if line.strip()]
    rows = rows[:max_samples]

    leaks = 0
    bad_lines = 0
    for row in rows:
        word = row["word"]
        prompt = format_chat(
            tokenizer,
            [
                {"role": "system", "content": SYSTEM_PROMPT},
                {"role": "user", "content": word},
            ],
            add_generation_prompt=True,
        )
        inputs = tokenizer([prompt], return_tensors="pt").to(model.device)
        output_ids = model.generate(
            **inputs,
            max_new_tokens=80,
            temperature=0.6,
            top_p=0.9,
            do_sample=True,
            pad_token_id=tokenizer.eos_token_id,
        )
        reply = tokenizer.decode(output_ids[0][inputs["input_ids"].shape[1]:], skip_special_tokens=True)
        reply = strip_thinking(reply)
        lines = [ln.strip() for ln in reply.splitlines() if ln.strip()]
        if contains_word(reply, word):
            leaks += 1
        if not (2 <= len(lines) <= 4):
            bad_lines += 1

    total = max(1, len(rows))
    return {
        "samples": len(rows),
        "leak_rate": round(leaks / total, 3),
        "line_rule_pass_rate": round(1.0 - bad_lines / total, 3),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Fine-tune Qwen3-0.6B with QLoRA and export GGUF.")
    parser.add_argument("--base-model", default="unsloth/Qwen3-0.6B")
    parser.add_argument("--train-file", type=Path, default=Path("training/riddles_train.jsonl"))
    parser.add_argument("--eval-file", type=Path, default=Path("training/riddles_eval.jsonl"))
    parser.add_argument("--output-dir", type=Path, default=Path("training/out/riddle-qwen3-0.6b"))
    parser.add_argument("--epochs", type=int, default=3)
    parser.add_argument("--lr", type=float, default=2e-4)
    parser.add_argument("--lora-r", type=int, default=16)
    parser.add_argument("--skip-gguf", action="store_true")
    args = parser.parse_args()

    from datasets import load_dataset
    from trl import SFTConfig, SFTTrainer
    from unsloth import FastLanguageModel, is_bfloat16_supported

    model, tokenizer = FastLanguageModel.from_pretrained(
        model_name=args.base_model,
        max_seq_length=512,
        load_in_4bit=True,
    )

    model = FastLanguageModel.get_peft_model(
        model,
        r=args.lora_r,
        lora_alpha=args.lora_r,
        lora_dropout=0,
        target_modules=[
            "q_proj", "k_proj", "v_proj", "o_proj",
            "gate_proj", "up_proj", "down_proj",
        ],
    )

    train_ds = load_dataset("json", data_files=str(args.train_file), split="train")
    eval_ds = load_dataset("json", data_files=str(args.eval_file), split="train")

    def to_text(batch):
        return {"text": format_chat(tokenizer, batch["messages"], add_generation_prompt=False)}

    train_ds = train_ds.map(to_text)
    eval_ds = eval_ds.map(to_text)

    use_bf16 = is_bfloat16_supported()
    trainer = SFTTrainer(
        model=model,
        tokenizer=tokenizer,
        train_dataset=train_ds,
        eval_dataset=eval_ds,
        args=SFTConfig(
            output_dir=str(args.output_dir / "checkpoints"),
            dataset_text_field="text",
            max_seq_length=512,
            per_device_train_batch_size=4,
            gradient_accumulation_steps=4,
            learning_rate=args.lr,
            num_train_epochs=args.epochs,
            warmup_ratio=0.05,
            lr_scheduler_type="cosine",
            logging_steps=10,
            eval_strategy="epoch",
            save_strategy="epoch",
            load_best_model_at_end=True,
            bf16=use_bf16,
            fp16=not use_bf16,
            report_to="none",
        ),
    )

    trainer.train()

    adapter_dir = args.output_dir / "lora-adapter"
    model.save_pretrained(str(adapter_dir))
    tokenizer.save_pretrained(str(adapter_dir))
    print(f"Saved LoRA adapter -> {adapter_dir}")

    metrics = evaluate_model(model, tokenizer, args.eval_file)
    print(f"Eval metrics: {json.dumps(metrics)}")

    if not args.skip_gguf:
        gguf_dir = args.output_dir / "gguf"
        model.save_pretrained_gguf(
            str(gguf_dir),
            tokenizer,
            quantization_method="q4_k_m",
        )
        print(f"Exported Q4_K_M GGUF -> {gguf_dir}")
        print("Next: upload the .gguf file to Hugging Face Hub (do NOT commit it to Git).")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())

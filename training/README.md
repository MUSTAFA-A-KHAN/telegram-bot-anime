# Fine-Tuning `Qwen3-0.6B` for Fast Single-Task Riddles

This pipeline gives you a **~400 MB** fine-tuned `Q4_K_M` model trained strictly on short 2–4 line rhyming riddles (with thinking tokens disabled), served via `llama-server` and cached in MongoDB.

## 1. Generate the dataset (`riddles_train.jsonl` + `riddles_eval.jsonl`)

Use any OpenAI-compatible model once as the "teacher" (Groq, OpenRouter, Gemini OpenAI endpoint, or local Ollama):

```bash
export LLM_BASE_URL="http://127.0.0.1:11434/v1"
export LLM_API_KEY="ollama"
export LLM_MODEL="llama3.2:3b"

python3 training/generate_dataset.py --words controller/translator/words.txt --limit 600
```

Every generated riddle is automatically filtered for:
- **2–4 lines**
- **No answer leak** (target word regex check)
- A **10% held-out eval split** (`training/riddles_eval.jsonl`)

## 2. Train on a free Google Colab / Kaggle T4 GPU

Upload `training/train_qwen3_0_6b.py`, `training/riddles_train.jsonl`, and `training/riddles_eval.jsonl`, then run:

```bash
pip install -q unsloth trl datasets
python3 training/train_qwen3_0_6b.py --epochs 3
```

Outputs:
- `training/out/riddle-qwen3-0.6b/lora-adapter/` (LoRA weights)
- `training/out/riddle-qwen3-0.6b/gguf/` (`Q4_K_M` `.gguf`, ~400 MB)

## 3. Host the `.gguf` on Hugging Face (not in Git)

```bash
pip install -q huggingface_hub
hf upload <your-hf-username>/riddle-qwen3-0.6b \
  training/out/riddle-qwen3-0.6b/gguf/*.gguf \
  riddle-qwen3-0.6b-q4_k_m.gguf
```

## 4. Evaluate your running server

```bash
python3 training/eval_riddles.py \
  --base-url http://127.0.0.1:8080/v1 \
  --model riddle-qwen3-0.6b \
  --eval-file training/riddles_eval.jsonl
```

Compare your **fine-tuned** model against the **un-tuned base** `Qwen3-0.6B` — track leak rate, 2–4 line compliance, and average latency (ms).

## 5. Deploy instantly with Docker (1.5–2 GB RAM host)

```bash
export MODEL_URL="https://huggingface.co/<your-hf-username>/riddle-qwen3-0.6b/resolve/main/riddle-qwen3-0.6b-q4_k_m.gguf"
docker compose -f deploy/docker-compose.yml up --build
```

Prefer Ollama locally? Use `Modelfile.finetuned`:
```bash
ollama create super-mario-llama -f Modelfile.finetuned
```

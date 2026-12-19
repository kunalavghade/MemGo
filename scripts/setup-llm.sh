#!/usr/bin/env bash
set -euo pipefail

EMBED_MODEL="${MEMGO_EMBEDDING_MODEL:-nomic-embed-text}"
CHAT_MODEL="${MEMGO_CHAT_MODEL:-qwen2.5:1.5b}"
EMBED_DIMS="${MEMGO_EMBEDDING_DIMENSIONS:-768}"
OLLAMA_URL="${OLLAMA_URL:-http://localhost:11434}"
LLAMA_PORT="${LLAMA_PORT:-8081}"
LLAMA_HF_MODEL="${LLAMA_HF_MODEL:-nomic-ai/nomic-embed-text-v1.5-GGUF:Q8_0}"

if command -v ollama >/dev/null 2>&1; then
  echo "Detected ollama"
  if ! curl -sf "${OLLAMA_URL}/api/tags" >/dev/null 2>&1; then
    echo "Starting ollama serve..."
    nohup ollama serve >/tmp/memgo-ollama.log 2>&1 &
    until curl -sf "${OLLAMA_URL}/api/tags" >/dev/null 2>&1; do
      sleep 1
    done
  fi
  echo "Pulling ${EMBED_MODEL}..."
  ollama pull "${EMBED_MODEL}"
  echo "Pulling ${CHAT_MODEL}..."
  ollama pull "${CHAT_MODEL}"
  echo ""
  echo "Ready! Start MemGo with:"
  echo "MEMGO_EMBEDDING_URL=${OLLAMA_URL} MEMGO_EMBEDDING_MODEL=${EMBED_MODEL} MEMGO_CHAT_MODEL=${CHAT_MODEL} MEMGO_EMBEDDING_DIMENSIONS=${EMBED_DIMS} POSTGRES_PORT=5433 make run MODE=postgres"
  exit 0
fi

if command -v llama-server >/dev/null 2>&1; then
  echo "Detected llama-server"
  echo "Starting llama-server on port ${LLAMA_PORT} with ${LLAMA_HF_MODEL}..."
  exec llama-server -hf "${LLAMA_HF_MODEL}" --embeddings --port "${LLAMA_PORT}"
fi

echo "Neither ollama nor llama-server found." >&2
echo "Install one with:" >&2
echo "  brew install ollama      (macOS)" >&2
echo "  brew install llama.cpp   (macOS)" >&2
exit 1

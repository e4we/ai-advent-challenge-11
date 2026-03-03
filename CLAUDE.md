# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project

Go CLI-приложение — интерактивный REPL-чат с Claude API (Anthropic). Поддерживает стриминг, персистентную историю в SQLite, 5 стратегий управления контекстом, загрузку файлов, отслеживание стоимости.

Модуль: `ai-advent-challenge-11` (в go.mod), Go 1.25.0.

## Build & Run

```bash
# Сборка
go build -o agent main.go

# Запуск (конфигурация из .env)
./agent

# С переопределением параметров
./agent -model claude-opus-4 -max-tokens 1024 -no-streaming
./agent -strategy sliding_window -window-size 30
./agent -strategy memory_layers -window-size 30
```

Тестов в проекте нет.

## Architecture

```
main.go                    — точка входа, парсинг CLI-флагов, фабрика стратегий
internal/
  config/
    config.go              — загрузка конфигурации (CLI > env > .env > defaults)
    dotenv.go              — парсер .env файлов
  agent/
    agent.go               — ядро: Agent struct, Send/SendStreaming, управление контекстом
    context.go             — анализ и визуализация контекстного окна (ASCII)
  repl/
    repl.go                — REPL-цикл, обработка slash-команд
    file.go                — загрузка файлов (текст/PDF, лимит 10 MB)
  history/
    history.go             — SQLite-персистенция (WAL mode)
  strategy/
    strategy.go            — интерфейс ContextStrategy + AfterResponseConfig
    summary.go             — SummaryStrategy (суммаризация старых сообщений)
    sliding_window.go      — SlidingWindow (окно последних N сообщений)
    sticky_facts.go        — StickyFacts (извлечение фактов через LLM)
    branching.go           — Branching (checkpoint'ы и ветки диалога)
    memory_layers.go       — MemoryLayers (3-слойная память: short/working/longterm)
  memory/
    memory.go              — файловое хранилище памяти (.memory/*.md)
  stats/
    stats.go               — статистика сессии (latency, токены, стоимость)
  pricing/
    pricing.go             — таблица цен моделей
    context.go             — таблица размеров контекстных окон
```

**Поток данных**: User Input → REPL → Agent.Send() → buildParams() (system + strategy.PrepareSystemExtra() + history) → Anthropic API → persistMessages() → strategy.AfterResponse() → stats.Add() → Display

**SQLite-таблицы**: messages, summaries, facts, branches, branch_messages.

**Стратегии контекста**:
- `summary` (default) — суммаризация батчами по ChunkSize, последние TailSize сообщений as-is
- `sliding_window` — только последние N сообщений, без LLM-вызовов
- `sticky_facts` — извлечение ключевых фактов через LLM, окно + факты в system prompt
- `branching` — checkpoint'ы и ветки диалога с переключением
- `memory_layers` — 3 слоя: краткосрочная (messages), рабочая (.memory/working.md), долговременная (.memory/longterm.md); LLM-классификатор после каждого ответа

## Key Dependencies

- `github.com/anthropics/anthropic-sdk-go` — клиент Anthropic API
- `modernc.org/sqlite` — чистая Go-реализация SQLite

## Configuration

Приоритет: CLI flags > env vars > `.env` file > defaults. Ключевые параметры:

- `ANTHROPIC_API_KEY` — обязательный
- `AGENT_MODEL` (default: `claude-haiku-4-5`), `AGENT_MAX_TOKENS` (512), `AGENT_TIMEOUT` (60s)
- `AGENT_STRATEGY` (summary), `AGENT_WINDOW_SIZE` (20)
- `AGENT_COMPRESSION` (false), `AGENT_TAIL_SIZE` (20), `AGENT_CHUNK_SIZE` (10)
- `AGENT_SUMMARY_MODEL`, `AGENT_FACTS_MODEL`, `AGENT_CLASSIFIER_MODEL` — модели для вспомогательных LLM-вызовов
- `AGENT_MEMORY_DIR` (.memory) — папка для файлов памяти (memory_layers)
- `AGENT_DB_PATH` (history.db), `AGENT_STREAMING` (true)

## Conventions

- UI и комментарии на русском языке
- Ошибки — user-facing строки на русском, warnings в stderr
- Оценка токенов: 1 rune ≈ 1 token (для визуализации; точный подсчёт — из API response)
- Graceful shutdown при Ctrl+C/SIGTERM с выводом итоговой статистики

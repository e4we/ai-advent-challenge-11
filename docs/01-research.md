# Исследование проекта: Claude CLI Agent

## 1. Обзор

Go CLI-приложение — интерактивный REPL-чат с Claude API (Anthropic). Поддерживает стриминг ответов, персистентную историю в SQLite (WAL), 4 стратегии управления контекстом, загрузку файлов (текст/PDF), отслеживание стоимости.

- **Модуль:** `ai-advent-challenge-11` (go.mod)
- **Go:** 1.25.0
- **Прямые зависимости:** `anthropic-sdk-go` v1.26.0, `modernc.org/sqlite` v1.46.1
- **Indirect зависимости:** 15 пакетов (uuid, gjson/sjson, go-humanize, go-strftime, bigfft, sync, sys, exp, libc, mathutil, memory, go-isatty, match, pretty)

---

## 2. Структура проекта

```
main.go                              — точка входа, CLI-флаги, фабрика стратегий
internal/
  config/
    config.go                        — Config struct, Load(), дефолты, валидация
    dotenv.go                        — парсер .env (не перезаписывает env vars)
  agent/
    agent.go                         — Agent struct, Send/SendStreaming, buildParams, persistMessages
    context.go                       — ContextInfo, оценка/масштабирование токенов, визуализация
  repl/
    repl.go                          — REPL-цикл, slash-команды, signal handling, баннер
    file.go                          — buildFileMessage: текст (UTF-8) и PDF (base64), лимит 10 МБ
  history/
    history.go                       — Store (SQLite), 5 таблиц, WAL mode, все CRUD-методы
  stats/
    stats.go                         — RequestStats, SessionStats, форматирование
  pricing/
    pricing.go                       — расчёт стоимости по таблице цен (longest substring match)
    context.go                       — размеры контекстных окон моделей
  strategy/
    strategy.go                      — ContextStrategy interface, AfterResponseConfig, StrategyDisplayInfo
    summary.go                       — SummaryStrategy: суммаризация батчами через LLM
    sliding_window.go                — SlidingWindow: последние N сообщений, остальное отбрасывается
    sticky_facts.go                  — StickyFacts: извлечение фактов через LLM + окно сообщений
    branching.go                     — Branching: checkpoint/branch/checkout, ветвление диалога
```

---

## 3. Архитектура и поток данных

### Инициализация

```
main.go
  → config.Load()                    — .env → env vars → дефолты
  → flag.Parse() + flag.Visit()      — CLI-флаги перекрывают config
  → валидация стратегии и WindowSize
  → buildStrategy(cfg)               — фабрика: создаёт ContextStrategy по cfg.Strategy
  → repl.Run(cfg, strat)
      → history.Open(cfg.DBPath)     — SQLite + WAL + CREATE TABLE (5 таблиц)
      → agent.New(cfg, store, strat) — создание Agent
      → agent.LoadHistory()          — strategy.LoadState() + strategy.LoadMessages()
      → printBanner()                — вывод конфигурации
      → signal.Notify(SIGINT/SIGTERM) — goroutine для graceful shutdown
      → REPL loop
```

### Обработка сообщения

```
User Input → REPL
  ├─ Slash-команда → handleCommand()
  └─ Текст → Agent.SendStreaming() или Agent.Send()
       1. history = append(history, userMsg)
       2. context.WithTimeout(cfg.Timeout)
       3. buildParams():
          a. model + maxTokens из config
          b. strategy.PrepareMessages(history) → сообщения для API
          c. cfg.SystemPrompt + strategy.PrepareSystemExtra() → system prompt
          d. temperature если задана
       4. API call (streaming или non-streaming)
       5. При ошибке: history = history[:len-1] (откат), return error
       6. history = append(history, assistantMsg)
       7. persistMessages(userMsg, assistantMsg):
          - Если Branching + ShouldPersistToBranch(): → store.SaveBranchMessage()
          - Иначе: → store.SaveMessage()
       8. stats.NewRequestStats() → pricing.CalculateCost()
       9. session.Add(reqStats)
      10. history = strategy.AfterResponse(ctx, client, cfg, history)
          - summary: compressIfNeeded (суммаризация батчами)
          - sliding_window: обрезка до windowSize
          - sticky_facts: updateFacts через LLM + обрезка до windowSize
          - branching: no-op
```

### Стриминг

При стриминге (`sendMessageStreaming`) обработка событий:
- `MessageStartEvent` → захват inputTokens
- `ContentBlockDeltaEvent` + `TextDelta` → запись в writer + накопление в StringBuffer
- `MessageDeltaEvent` → захват outputTokens

Ошибка стрима проверяется после завершения итерации (`stream.Err()`), до построения assistantMsg.

---

## 4. Конфигурация

### Config struct (`internal/config/config.go`)

```go
type Config struct {
    APIKey             string        // ANTHROPIC_API_KEY (обязательный)
    Model              string        // AGENT_MODEL
    MaxTokens          int           // AGENT_MAX_TOKENS
    Temperature        *float64      // AGENT_TEMPERATURE (nil = API default)
    Timeout            time.Duration // AGENT_TIMEOUT
    SystemPrompt       string        // AGENT_SYSTEM_PROMPT
    Streaming          bool          // AGENT_STREAMING
    DBPath             string        // AGENT_DB_PATH
    CompressionEnabled bool          // AGENT_COMPRESSION
    TailSize           int           // AGENT_TAIL_SIZE
    ChunkSize          int           // AGENT_CHUNK_SIZE
    SummaryModel       string        // AGENT_SUMMARY_MODEL
    Strategy           string        // AGENT_STRATEGY
    WindowSize         int           // AGENT_WINDOW_SIZE
    FactsModel         string        // AGENT_FACTS_MODEL
}
```

### Параметры и дефолты

| Параметр | Тип | Default | Описание |
|----------|-----|---------|----------|
| `ANTHROPIC_API_KEY` | string | обязательный | API-ключ Anthropic |
| `AGENT_MODEL` | string | `claude-haiku-4-5` | Модель |
| `AGENT_MAX_TOKENS` | int | 512 | Макс. токенов ответа |
| `AGENT_TEMPERATURE` | float64 | nil (API default) | Температура генерации |
| `AGENT_TIMEOUT` | duration | 60s | Таймаут запроса |
| `AGENT_SYSTEM_PROMPT` | string | `""` | Системный промпт |
| `AGENT_STREAMING` | bool | true | Стриминг |
| `AGENT_DB_PATH` | string | `history.db` | Путь к SQLite |
| `AGENT_COMPRESSION` | bool | false | Компрессия контекста (для summary) |
| `AGENT_TAIL_SIZE` | int | 20 | Хвост — не сжимать последних N |
| `AGENT_CHUNK_SIZE` | int | 10 | Размер batch суммаризации |
| `AGENT_SUMMARY_MODEL` | string | `""` (= основная) | Модель для суммаризации |
| `AGENT_STRATEGY` | string | `summary` | Стратегия: `summary`, `sliding_window`, `sticky_facts`, `branching` |
| `AGENT_WINDOW_SIZE` | int | 20 | Размер окна для sliding_window и sticky_facts |
| `AGENT_FACTS_MODEL` | string | `""` (= основная) | Модель для извлечения фактов |

### Приоритет загрузки

1. **CLI-флаги** — только явно переданные (через `flag.Visit()`)
2. **Переменные окружения** — `os.Getenv()`
3. **.env файл** — `LoadDotenv()`, не перезаписывает уже установленные env vars
4. **Дефолты** — константы в config.go

### CLI-флаги

| Флаг | Тип | Описание |
|------|-----|----------|
| `-model` | string | Модель Claude |
| `-max-tokens` | int | Макс. токенов ответа |
| `-temperature` | float64 | Температура (default -1 = не задано) |
| `-timeout` | int | Таймаут в секундах |
| `-system` | string | Системный промпт |
| `-no-streaming` | bool | Отключить стриминг |
| `-no-compression` | bool | Отключить компрессию |
| `-strategy` | string | Стратегия контекста |
| `-window-size` | int | Размер окна |

### Валидация

- `APIKey` — обязательный, ошибка при отсутствии
- `MaxTokens`, `TailSize`, `ChunkSize`, `WindowSize` — положительные числа
- `TailSize >= ChunkSize` — перекрёстная валидация
- `Strategy` — одно из 4 допустимых значений
- Валидация стратегии проводится дважды: в `config.Load()` и в `main()` после применения CLI-флагов

### Парсер .env (`internal/config/dotenv.go`)

- Построчное чтение файла `.env`
- Пропускает пустые строки и комментарии (`#`)
- Парсит `KEY=VALUE`, разделитель — первый `=`
- Снимает парные кавычки (`"..."` или `'...'`)
- **Не перезаписывает** уже установленные переменные окружения
- Отсутствие файла — не ошибка (возвращает nil)

---

## 5. Agent (`internal/agent/agent.go`)

### Struct

```go
type Agent struct {
    client   anthropic.Client
    cfg      *config.Config
    history  []anthropic.MessageParam   // in-memory, мутабельный
    session  *stats.SessionStats
    store    *history.Store              // nil = без персистенции
    strategy strategy.ContextStrategy
}
```

### Конструктор `New(cfg, store, strat)`

Создаёт Anthropic SDK клиент через `anthropic.NewClient(option.WithAPIKey(cfg.APIKey))`. Store может быть nil — тогда история не сохраняется на диск.

### `LoadHistory()`

1. Если store == nil → return nil
2. `strategy.LoadState(store)` — загружает состояние стратегии (summaries, facts, branches)
3. `strategy.LoadMessages(store)` — загружает сообщения согласно стратегии
4. Присваивает результат в `a.history`

### `Send(ctx, input)` / `SendStreaming(ctx, input, writer)`

Обёртки: создают `anthropic.NewUserMessage(anthropic.NewTextBlock(input))` и делегируют в `sendMessage()` / `sendMessageStreaming()`.

### `SendMessage(ctx, msg)` / `SendMessageStreaming(ctx, msg, writer)`

Принимают произвольный `MessageParam` (для файлов с документами). Делегируют в те же внутренние методы.

### `sendMessage()` — non-streaming

1. Добавляет userMsg в history
2. Создаёт `context.WithTimeout(ctx, cfg.Timeout)`
3. `buildParams()` → `client.Messages.New(reqCtx, params)`
4. При ошибке: откат `history = history[:len-1]`, возврат `fmtError(err)`
5. Извлекает текст из response (`extractText`)
6. Создаёт assistantMsg, добавляет в history
7. `persistMessages(userMsg, assistantMsg)`
8. Создаёт RequestStats, добавляет в session
9. `history = strategy.AfterResponse(ctx, client, cfg, history)`
10. Возвращает text, reqStats, nil

### `sendMessageStreaming()` — streaming

Отличия от non-streaming:
- Использует `client.Messages.NewStreaming(reqCtx, params)`
- Итерирует события: `MessageStartEvent`, `ContentBlockDeltaEvent` (→ TextDelta), `MessageDeltaEvent`
- Пишет текст в writer в реальном времени и накапливает в StringBuffer
- Ошибка стрима проверяется после цикла через `stream.Err()`
- Остальной flow идентичен sendMessage

### `ClearHistory()`

1. Сброс `history = make([]anthropic.MessageParam, 0)`
2. Если store != nil: `store.Clear()` (удаляет все 5 таблиц)
3. `strategy.Clear(store)` — сброс состояния стратегии

### `persistMessages(msgs...)`

- Если store == nil → return
- Если стратегия — `*strategy.Branching` и `ShouldPersistToBranch()` возвращает (branchID, true):
  - Сохраняет в `store.SaveBranchMessage(branchID, msg)`
- Иначе: сохраняет в `store.SaveMessage(msg)`
- Ошибки логируются в stderr, но не прерывают работу

### `buildParams()`

```go
params := anthropic.MessageNewParams{
    Model:     anthropic.Model(cfg.Model),
    MaxTokens: int64(cfg.MaxTokens),
    Messages:  strategy.PrepareMessages(history),
}
```

System prompt собирается из двух частей:
1. `cfg.SystemPrompt` (если не пустой)
2. `strategy.PrepareSystemExtra()` (если не пустой)

Объединяются через `"\n\n"` и передаются как один `TextBlockParam`.

Temperature устанавливается, только если `cfg.Temperature != nil`.

### Branching-методы

`Checkpoint(name)`, `Branch(name)`, `Branches()`, `Checkout(name)` — делегируют в `strategy.(*Branching)` с type assertion. Если стратегия не branching — возвращают ошибку.

### `fmtError(err)`

Маппинг кодов ошибок API:
- 401 → "ошибка авторизации: неверный или отсутствующий ANTHROPIC_API_KEY"
- 429 → "превышен лимит запросов (rate limit): подождите и повторите"
- 529 → "сервис Anthropic перегружен: попробуйте позже"
- Остальное → оригинальная ошибка

### `extractText(content)`

Итерирует `[]anthropic.ContentBlockUnion`, собирает текст из блоков с `Type == "text"` через StringBuilder.

---

## 6. Анализ контекста (`internal/agent/context.go`)

### ContextInfo struct

Содержит полную разбивку использования контекстного окна:
- Модель, размер окна, known/unknown
- `LastInputTokens` — точное значение из последнего API-ответа
- Эвристические оценки: SystemPromptEst, UserMessagesEst, AssistantMsgEst, SummaryEst
- Масштабированные значения: *Scaled — пропорционально LastInputTokens
- `HasAccurateTotal` — true если есть данные для масштабирования
- Данные стратегии: StrategyInfo, CompressionActive, SummaryCount, CompressedMsgCount

### `ContextInfo()` — алгоритм

1. `pricing.ContextWindow(model)` → размер окна и known-флаг
2. `strategy.StrategyInfo()` → данные стратегии для визуализации
3. Оценка компонентов через `estimateTokens()`:
   - SystemPromptEst = estimateTokens(cfg.SystemPrompt) — только базовый промпт
   - SummaryEst = estimateTokens(strategy.PrepareSystemExtra()) — отдельно от base prompt
   - Сообщения через `strategy.PrepareMessages(history)` — user и assistant раздельно
4. `TotalEstimated = SystemPromptEst + SummaryEst + UserMessagesEst + AssistantMsgEst`
5. Масштабирование: если `LastInputTokens > 0` и `TotalEstimated > 0`:
   - `ratio = LastInputTokens / TotalEstimated`
   - Каждый компонент умножается на ratio
   - `TotalScaled = LastInputTokens`
   - `HasAccurateTotal = true`
6. Иначе: Scaled-значения = Estimated-значения

### `estimateTokens(text)`

Эвристика: `utf8.RuneCountInString(text)` — 1 руна ≈ 1 токен.

### `extractTextFromParam(msg)`

Извлекает текст из MessageParam: текстовые блоки, PlainTextSource документов. Base64 PDF заменяется маркером `"[PDF-документ]"`.

### `formatStrategyInfo(si)`

Форматирует StrategyDisplayInfo для отображения:
- branching: `"branching (ветка: X, всего: N)"`
- sticky_facts: `"sticky_facts (фактов: N)"`
- sliding_window: `"sliding_window"`
- summary: `"summary (summaries: N, сжато: M)"` или просто `"summary"`

---

## 7. Strategy — интерфейс и реализации

### ContextStrategy interface (`internal/strategy/strategy.go`)

```go
type ContextStrategy interface {
    Name() string
    LoadState(store *history.Store) error
    LoadMessages(store *history.Store) ([]anthropic.MessageParam, error)
    PrepareMessages(history []anthropic.MessageParam) []anthropic.MessageParam
    PrepareSystemExtra() string
    AfterResponse(ctx context.Context, client anthropic.Client,
        cfg AfterResponseConfig, history []anthropic.MessageParam) []anthropic.MessageParam
    Clear(store *history.Store) error
    StrategyInfo() StrategyDisplayInfo
}
```

### AfterResponseConfig

```go
type AfterResponseConfig struct {
    Model        string
    SummaryModel string
    MaxTokens    int
    Timeout      time.Duration
}
```

### StrategyDisplayInfo

```go
type StrategyDisplayInfo struct {
    Name           string
    SummaryCount   int
    CompressedMsgs int
    FactCount      int
    BranchName     string
    BranchCount    int
    ExtraLines     []string
}
```

### Вспомогательные функции

- `extractMsgText(msg)` — извлекает текст из MessageParam (текстовые блоки + PlainTextSource + `"[PDF-документ]"` для base64)
- `extractResponseText(content)` — извлекает текст из `[]ContentBlockUnion` по `Type == "text"`

---

### 7.1 SummaryStrategy (`internal/strategy/summary.go`)

**Суммаризация батчами через LLM.** При `compressionEnabled=false` — no-op стратегия.

**Struct:**
```go
type SummaryStrategy struct {
    summaries          []string       // накопленные summaries в памяти
    tailSize           int            // последних N сообщений не сжимать
    chunkSize          int            // размер batch для суммаризации
    compressionEnabled bool           // вкл/выкл
    store              *history.Store // для persistSummary
}
```

**Поведение методов:**

| Метод | Поведение |
|-------|-----------|
| `LoadState` | Если compression=true: загружает summaries из БД. Иначе: no-op. Сохраняет store. |
| `LoadMessages` | Если compression=true и есть summaries: `store.LoadAfter(maxEndMsgID)`. Иначе: `store.LoadAll()`. |
| `PrepareMessages` | Возвращает history без изменений. |
| `PrepareSystemExtra` | Если есть summaries: оборачивает в `<conversation_summary>...\n---\n...</conversation_summary>`. Иначе: `""`. |
| `AfterResponse` | Если compression=false или `len(h) <= tailSize+chunkSize`: no-op. Иначе: цикл суммаризации батчами. |
| `Clear` | `summaries = nil` |
| `StrategyInfo` | Считает compressedMsgs из БД (сумма MsgCount всех summaries). |

**Алгоритм компрессии (`AfterResponse`):**
1. `archiveEnd = len(h) - tailSize`
2. Пока `archiveEnd >= chunkSize`:
   - Берёт первые `chunkSize` сообщений из h
   - `summarize(ctx, client, cfg, chunk)` — API-вызов с промптом суммаризации
   - `persistSummary(text, chunkSize)` — сохранение в SQLite
   - Добавляет summary в `s.summaries`
   - `h = h[chunkSize:]`, `archiveEnd -= chunkSize`
3. При ошибке суммаризации: логирует в stderr, возвращает h без изменений

**Суммаризация (`summarize`):**
- Форматирует сообщения как `"role: text"`, разделённые `\n`
- Модель: `cfg.SummaryModel` если задана, иначе `cfg.Model`
- System prompt: "Кратко суммаризируй следующий фрагмент диалога. Сохрани ключевые факты, решения и контекст. Ответ дай одним абзацем на том же языке, на котором вёлся диалог."
- MaxTokens: 1024

**Персистенция summary (`persistSummary`):**
1. Загружает все существующие summaries для подсчёта offset
2. `compressedCount = сумма MsgCount всех summaries`
3. `startID = store.MessageIDAt(compressedCount)`
4. `endID = store.MessageIDAt(compressedCount + count - 1)`
5. `store.SaveSummary(text, startID, endID, count)`
6. Ошибки логируются в stderr, не прерывают работу

---

### 7.2 SlidingWindow (`internal/strategy/sliding_window.go`)

**Скользящее окно: последние N сообщений, остальное отбрасывается.**

**Struct:**
```go
type SlidingWindow struct {
    windowSize int
}
```

**Поведение методов:**

| Метод | Поведение |
|-------|-----------|
| `LoadState` | No-op (нет состояния). |
| `LoadMessages` | `store.LoadLast(windowSize)` |
| `PrepareMessages` | Возвращает h без изменений. |
| `PrepareSystemExtra` | `""` |
| `AfterResponse` | Если `len(h) > windowSize`: `h[len(h)-windowSize:]`. Иначе: h. |
| `Clear` | No-op. |
| `StrategyInfo` | ExtraLines: `["Размер окна: N"]` |

**Вспомогательные функции:**
- `formatLine(label, value)` — форматирует `"label: value"`
- `itoa(n)` — ручное преобразование int в string без strconv

---

### 7.3 StickyFacts (`internal/strategy/sticky_facts.go`)

**Извлечение ключевых фактов из диалога через LLM. Факты хранятся в system prompt, сообщения обрезаются до окна.**

**Struct:**
```go
type StickyFacts struct {
    facts      map[string]string // ключ → значение факта
    windowSize int               // размер окна сообщений
    factsModel string            // модель для извлечения фактов (пустая = основная)
    store      *history.Store
}
```

**Поведение методов:**

| Метод | Поведение |
|-------|-----------|
| `LoadState` | `store.LoadFacts()` → загружает facts map из БД. |
| `LoadMessages` | `store.LoadLast(windowSize)` |
| `PrepareMessages` | Если `len(h) > windowSize`: `h[len(h)-windowSize:]`. Иначе: h. |
| `PrepareSystemExtra` | Если есть facts: формирует `<known_facts>\nkey1: value1\nkey2: value2\n</known_facts>`. Ключи сортируются. Иначе: `""`. |
| `AfterResponse` | 1) `updateFacts()` из последних 2 сообщений. 2) Обрезка до windowSize. |
| `Clear` | `facts = make(map[string]string)` + `store.ClearFacts()` |
| `StrategyInfo` | ExtraLines: `["Фактов: N, окно: M сообщений"]` |

**Обновление фактов (`updateFacts`):**
1. Форматирует текущие факты (sorted keys)
2. Формирует промпт с инструкциями:
   - Текущие факты
   - Последнее сообщение пользователя
   - Ответ ассистента
   - Правила: сохранять, добавлять, удалять (пустая строка = удаление)
3. API-вызов: модель = `factsModel` или основная, MaxTokens = 1024
4. Извлекает JSON из ответа через `extractJSON()` (ищет первый `{` и последний `}`)
5. Парсит JSON в `map[string]any`
6. Для каждого ключа:
   - Если значение пустое: удаляет из facts + `store.DeleteFact(key)`
   - Если значение не пустое: обновляет facts + `store.SaveFact(key, value)`
7. Ошибки персистенции логируются в stderr

---

### 7.4 Branching (`internal/strategy/branching.go`)

**Ветвление диалога: checkpoint, создание веток, переключение между ними.**

**Struct:**
```go
type Branch struct {
    ID            int64
    Name          string
    CheckpointIdx int                      // кол-во сообщений в prefix
    Messages      []anthropic.MessageParam // сообщения после checkpoint
}

type Branching struct {
    branches      map[string]*Branch
    currentBranch string     // "" = нет checkpoint
    checkpointIdx int        // кол-во сообщений в shared prefix
    hasCheckpoint bool
    store         *history.Store
}
```

**Поведение методов:**

| Метод | Поведение |
|-------|-----------|
| `LoadState` | Загружает ветки из `store.LoadBranches()`. Устанавливает checkpointIdx, hasCheckpoint. Выбирает текущую ветку: "main" если есть, иначе первую. |
| `LoadMessages` | Без checkpoint: `store.LoadAll()`. С checkpoint: `store.LoadFirst(checkpointIdx)` + `store.LoadBranchMessages(br.ID)`. |
| `PrepareMessages` | Возвращает h без изменений. |
| `PrepareSystemExtra` | `""` |
| `AfterResponse` | Возвращает h без изменений (нет автоматической обрезки). |
| `Clear` | Сброс всех полей + `store.ClearBranches()`. |
| `StrategyInfo` | ExtraLines: `["Checkpoint: N сообщений в prefix"]` если есть checkpoint. |

**Операции ветвления:**

**`ShouldPersistToBranch()`** — возвращает `(branchID, true)` если есть checkpoint и текущая ветка. Вызывается из `Agent.persistMessages()` для маршрутизации сообщений.

**`DoCheckpoint(name, historyLen, store)`:**
1. Если name пустой: auto-имя `"cp-N"`
2. `checkpointIdx = historyLen`, `hasCheckpoint = true`
3. Если ветки "main" нет — создаёт её: `createBranchInDB("main", historyLen, store)`
4. `currentBranch = "main"`

**`DoBranch(name, store)`:**
1. Проверяет: checkpoint должен существовать
2. Проверяет: ветка не должна уже существовать
3. `createBranchInDB(name, checkpointIdx, store)`
4. Создаёт Branch с пустыми Messages
5. `currentBranch = name`

**`DoCheckout(name, store)`:**
1. Находит ветку по имени
2. `currentBranch = name`
3. Загружает prefix: `store.LoadFirst(checkpointIdx)`
4. Загружает сообщения ветки: `store.LoadBranchMessages(br.ID)`
5. Возвращает prefix + branchMsgs

**`createBranchInDB(name, checkpointIdx, store)`:**
- Если store == nil: монотонный ID `int64(len(branches) + 1)`
- Иначе: `store.CreateBranch(name, checkpointIdx)`

---

## 8. Модель данных (SQLite) (`internal/history/history.go`)

### Инициализация

`Open(dbPath)` — открывает/создаёт SQLite БД, включает WAL mode, создаёт 5 таблиц. При ошибке в любом DDL — закрывает БД и возвращает ошибку.

### Таблицы

```sql
messages (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    role         TEXT NOT NULL,           -- "user" | "assistant"
    content      TEXT NOT NULL,           -- человекочитаемый текст (извлечённый)
    message_json TEXT NOT NULL,           -- полная JSON-сериализация MessageParam
    created_at   DATETIME NOT NULL DEFAULT (datetime('now'))
)

summaries (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    summary_text TEXT NOT NULL,
    start_msg_id INTEGER NOT NULL,       -- ссылка на messages.id
    end_msg_id   INTEGER NOT NULL,       -- ссылка на messages.id
    msg_count    INTEGER NOT NULL,
    created_at   DATETIME NOT NULL DEFAULT (datetime('now'))
)

facts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    key        TEXT NOT NULL UNIQUE,
    value      TEXT NOT NULL,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
)

branches (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    name            TEXT NOT NULL UNIQUE,
    checkpoint_idx  INTEGER NOT NULL,    -- кол-во сообщений в prefix
    created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
)

branch_messages (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    branch_id    INTEGER NOT NULL REFERENCES branches(id),
    role         TEXT NOT NULL,
    content      TEXT NOT NULL,
    message_json TEXT NOT NULL,
    created_at   DATETIME DEFAULT CURRENT_TIMESTAMP
)
```

### Методы Store

**Messages:**
| Метод | SQL | Описание |
|-------|-----|----------|
| `SaveMessage(msg)` | `INSERT INTO messages (role, content, message_json) VALUES (?, ?, ?)` | Сериализует MessageParam в JSON, извлекает content через extractContent |
| `LoadAll()` | `SELECT message_json FROM messages ORDER BY id ASC` | Все сообщения хронологически |
| `LoadFirst(n)` | `SELECT message_json FROM messages ORDER BY id ASC LIMIT ?` | Первые n сообщений |
| `LoadLast(n)` | Подзапрос: `SELECT id, message_json ORDER BY id DESC LIMIT ? → ORDER BY id ASC` | Последние n хронологически |
| `LoadAfter(afterID)` | `SELECT message_json FROM messages WHERE id > ? ORDER BY id ASC` | Сообщения после указанного ID |
| `MessageIDAt(offset)` | `SELECT id FROM messages ORDER BY id ASC LIMIT 1 OFFSET ?` | ID по 0-based offset |

**Summaries:**
| Метод | SQL |
|-------|-----|
| `SaveSummary(text, startID, endID, count)` | `INSERT INTO summaries (summary_text, start_msg_id, end_msg_id, msg_count) VALUES (?, ?, ?, ?)` |
| `LoadSummaries()` | `SELECT id, summary_text, start_msg_id, end_msg_id, msg_count FROM summaries ORDER BY id ASC` |
| `ClearSummaries()` | `DELETE FROM summaries` |

**Facts:**
| Метод | SQL |
|-------|-----|
| `SaveFact(key, value)` | `INSERT OR REPLACE INTO facts (key, value, updated_at) VALUES (?, ?, datetime('now'))` |
| `DeleteFact(key)` | `DELETE FROM facts WHERE key = ?` |
| `LoadFacts()` | `SELECT key, value FROM facts` → `map[string]string` |
| `ClearFacts()` | `DELETE FROM facts` |

**Branches:**
| Метод | SQL |
|-------|-----|
| `CreateBranch(name, checkpointIdx)` | `INSERT INTO branches (name, checkpoint_idx) VALUES (?, ?)` → `LastInsertId()` |
| `LoadBranches()` | `SELECT id, name, checkpoint_idx FROM branches ORDER BY id ASC` |
| `SaveBranchMessage(branchID, msg)` | `INSERT INTO branch_messages (branch_id, role, content, message_json) VALUES (?, ?, ?, ?)` |
| `LoadBranchMessages(branchID)` | `SELECT message_json FROM branch_messages WHERE branch_id = ? ORDER BY id ASC` |
| `ClearBranches()` | `DELETE FROM branch_messages` + `DELETE FROM branches` |
| `DeleteBranch(name)` | SELECT id → `DELETE FROM branch_messages WHERE branch_id = ?` → `DELETE FROM branches WHERE id = ?` |

**Общие:**
| Метод | Описание |
|-------|----------|
| `Clear()` | `DELETE FROM` для всех 5 таблиц в порядке: branch_messages, branches, facts, summaries, messages |
| `Close()` | `db.Close()` |

**Helpers:**
- `scanMessages(rows)` — итерирует rows, десериализует JSON в `[]anthropic.MessageParam`
- `extractContent(msg)` — сериализует msg.Content в JSON, парсит блоки, возвращает конкатенацию текстовых блоков

---

## 9. REPL (`internal/repl/repl.go`)

### `Run(cfg, strat)`

1. `history.Open(cfg.DBPath)` — ошибка → предупреждение в stderr (не фатально)
2. `agent.New(cfg, store, strat)`
3. `ag.LoadHistory()` — ошибка → предупреждение. Если загружено > 0 сообщений → "Восстановлена история диалога (N сообщений)."
4. `printBanner(cfg, ag.StrategyName())`
5. Signal handling: goroutine ожидает `os.Interrupt` / `syscall.SIGTERM` → "Завершение сессии..." → статистика → `os.Exit(0)`
6. REPL loop:
   - Prompt: `"You> "`
   - `reader.ReadString('\n')` — EOF → статистика → return
   - `strings.TrimSpace(line)` — пустое → continue
   - Если `strings.HasPrefix(input, "/")` → `handleCommand()` — если true → return
   - Иначе: `"Assistant> "` → Send/SendStreaming → статистика
   - Ошибки → stderr, continue

### Slash-команды

| Команда | Действие |
|---------|----------|
| `/exit`, `/quit` | Статистика сессии → return true |
| `/clear` | `ag.ClearHistory()` → "История диалога очищена." |
| `/stats` | Если requests == 0: "Нет запросов". Иначе: `sess.FormatSession()` |
| `/context` | `printContext(ag.ContextInfo())` |
| `/file <путь> [промпт]` | `handleFileCommand()` |
| `/showsummary` | Только для стратегии summary: `printSummaries(ag.Summaries())` |
| `/checkpoint [имя]` | `ag.Checkpoint(name)` → "Checkpoint создан." |
| `/branch <имя>` | `ag.Branch(parts[1])` → "Ветка создана. Переключено на неё." |
| `/branches` | Список веток, текущая отмечена `"* "`. Сортировка по имени. |
| `/checkout <имя>` | `ag.Checkout(parts[1])` → "Переключено на ветку." |
| `/help` | `printHelp(ag.StrategyName())` |
| Неизвестная | "Неизвестная команда: ..." |

### Баннер

```
╔══════════════════════════════════════════╗
║          Claude CLI Agent v1.0           ║
╚══════════════════════════════════════════╝
Модель:          [model]
Макс. токены:    [maxTokens]
Температура:     [temp или "по умолчанию"]
Таймаут:         [timeout]
Стриминг:        [вкл/выкл]
Системный пр.:   [systemPrompt или "(нет)", обрезка на 37 символах + "..."]
Стратегия:       [strategyName]
Компрессия:      вкл (tail=N, chunk=M)    ← только если summary + compression=true
```

### Визуализация контекста (`printContext`)

- Модель, стратегия (форматированная), размер окна
- ExtraLines от стратегии
- Компоненты: системный промпт, summaries, сообщения user, сообщения assistant
- Каждый компонент: `"  label    [████░░░░░░] ~NNN т"`
- Прогресс-бар использования окна: `[████████████████████░░░░░░░░░░░░░░░░] XX.X%`
- "Использовано: N / M токенов", "Осталось: K токенов"
- Префикс "~" если `HasAccurateTotal == false`

### Вспомогательные функции REPL

- `renderBar(pct, width)` — `[█...░...]`, `filled = int(pct / 100 * width)`, ограничен `[0, width]`
- `formatTokenCount(n)` — разделитель тысяч пробелом: `1500000` → `"1 500 000"`
- `printComponent(label, tokens, total, prefix)` — строка компонента с мини-баром (width=16)

---

## 10. Загрузка файлов (`internal/repl/file.go`)

### `buildFileMessage(filePath, prompt)`

**Валидация:**
1. `os.Stat(filePath)` — ошибки: "файл не найден", "ошибка доступа"
2. `info.IsDir()` → "указан путь к директории"
3. `info.Size() > maxFileSize (10 МБ)` → "файл слишком большой"

**Чтение:** `os.ReadFile(filePath)`

**Определение типа:**
- PDF: `strings.EqualFold(filepath.Ext(filePath), ".pdf")` — case-insensitive
- Остальное: текстовые файлы

**Промпт по умолчанию:** `"Файл: " + fileName`

**Построение MessageParam:**
- Текстовый блок: `anthropic.NewTextBlock(prompt)`
- Документ:
  - PDF: `DocumentBlockParam` с `Base64PDFSourceParam` (base64-кодирование)
  - Текст: `DocumentBlockParam` с `PlainTextSourceParam` (проверка `utf8.Valid(data)`, иначе ошибка "содержит бинарные данные")
- Оба блока: `Title = fileName`
- Возврат: `anthropic.NewUserMessage(textBlock, docBlock)`

---

## 11. Статистика (`internal/stats/stats.go`)

### RequestStats

```go
type RequestStats struct {
    Duration     time.Duration
    InputTokens  int64
    OutputTokens int64
    Cost         float64
    CostKnown    bool
}
```

`NewRequestStats(model, duration, inputTokens, outputTokens)` — вычисляет стоимость через `pricing.CalculateCost()`.

`FormatRequest()`:
- С ценой: `"[ 1.23s | контекст: 150 | ответ: 420 | всего: 570 | $0.0082 ]"`
- Без цены: `"[ 1.23s | контекст: 150 | ответ: 420 | всего: 570 | $? ]"`

### SessionStats

```go
type SessionStats struct {
    Requests        int
    TotalDuration   time.Duration
    TotalInput      int64
    TotalOutput     int64
    TotalCost       float64
    CostKnown       bool
    LastInputTokens int64   // inputTokens последнего запроса (≈ размер контекста)
}
```

`Add(r)` — инкремент, аккумуляция. `LastInputTokens = r.InputTokens` (перезаписывается каждый раз). `CostKnown = true` если хотя бы один запрос имел известную цену.

`FormatSession()`:
- `"Сессия: N запросов | Xs | контекст: M | сгенерировано: K | $C"` (или `$?`)
- "контекст" = `LastInputTokens` (последний запрос, не сумма)

---

## 12. Pricing (`internal/pricing/`)

### Таблица цен (`pricing.go`)

| Подстрока model ID | Input $/M | Output $/M |
|---------------------|-----------|------------|
| `claude-opus-4` | 5.00 | 25.00 |
| `claude-sonnet-4` | 3.00 | 15.00 |
| `claude-haiku-4-5` | 1.00 | 5.00 |
| `claude-3-5-haiku` | 0.80 | 4.00 |

### `CalculateCost(modelID, inputTokens, outputTokens)`

1. `lower = strings.ToLower(modelID)`
2. Ищет самый длинный подстроковый match в таблице prices
3. Если не найден: `(0, false)`
4. `cost = inputTokens/1M × inputPerMTok + outputTokens/1M × outputPerMTok`
5. Возвращает `(cost, true)`

### Таблица контекстных окон (`context.go`)

| Подстрока model ID | Контекстное окно |
|---------------------|------------------|
| `claude-opus-4` | 200 000 |
| `claude-sonnet-4` | 200 000 |
| `claude-haiku-4-5` | 200 000 |
| `claude-3-5-haiku` | 200 000 |

### `ContextWindow(modelID)`

Алгоритм идентичен `CalculateCost`: longest substring match → `(window, true)` или `(0, false)`.

---

## 13. Фабрика стратегий (`main.go:buildStrategy`)

```go
func buildStrategy(cfg *config.Config) strategy.ContextStrategy {
    switch cfg.Strategy {
    case "sliding_window":
        return strategy.NewSlidingWindow(cfg.WindowSize)
    case "sticky_facts":
        return strategy.NewStickyFacts(cfg.WindowSize, cfg.FactsModel)
    case "branching":
        return strategy.NewBranching()
    default: // "summary"
        return strategy.NewSummaryStrategy(cfg.CompressionEnabled, cfg.TailSize, cfg.ChunkSize)
    }
}
```

---

## 14. Обработка ошибок

### Паттерны

1. **Конфигурация** — ошибки валидации → stderr + `os.Exit(1)`. Сообщения на русском.
2. **БД (Open, Load)** — ошибки оборачиваются через `fmt.Errorf("контекст: %w", err)` и пробрасываются вверх.
3. **Персистенция сообщений** — ошибки логируются в stderr как предупреждения (`"Предупреждение: ..."`) и не прерывают работу.
4. **API** — ошибки маппятся через `fmtError()` (401, 429, 529), user message откатывается из in-memory history.
5. **Стратегии (AfterResponse)** — ошибки суммаризации/обновления фактов логируются в stderr, history возвращается без изменений.
6. **REPL** — ошибки API/файлов выводятся в stderr, цикл продолжается.

### Graceful shutdown

- `signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)` — goroutine
- При сигнале: вывод статистики → `os.Exit(0)`
- БД закрывается через `defer store.Close()` в `Run()`
- При EOF (Ctrl+D): вывод статистики → return из `Run()`

---

## 15. Тесты

Тесты в проекте отсутствуют. Нет файлов `*_test.go`.

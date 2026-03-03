# План: Модель памяти (Memory Layers) для CLI-агента

## Контекст

Требуется реализовать явную модель памяти с минимум 3 слоями, где разные типы информации хранятся отдельно и явно классифицируются. Текущая архитектура уже поддерживает подключаемые стратегии через интерфейс `ContextStrategy` — новая стратегия `memory_layers` встраивается в существующий фреймворк.

**Ключевое решение**: рабочая и долговременная память хранятся в md-файлах в папке `.memory/`, а не в SQLite. Это делает данные человекочитаемыми и редактируемыми вручную. SQLite (`history.go`) не затрагивается.

## Три слоя памяти

| Слой | Хранение | Влияние на ответы | Очистка при `/clear` |
|------|----------|-------------------|----------------------|
| **Краткосрочная** — последние N сообщений диалога | In-memory `[]MessageParam` + таблица `messages` (как раньше) | Передаётся как `messages` в API | Да |
| **Рабочая** — контекст текущей задачи | Файл `.memory/working.md` + in-memory слайс | XML-блок `<working_memory>` в system prompt | Да |
| **Долговременная** — профиль, решения, знания | Файл `.memory/longterm.md` + in-memory слайс | XML-блок `<long_term_memory>` в system prompt | **Нет** (переживает `/clear`) |

## Формат md-файлов

### `.memory/working.md`
```markdown
## goal

- auth: Реализовать JWT-авторизацию для API
- perf: Оптимизировать время ответа до <200мс

## constraint

- deadline: До конца текущего спринта
- compat: Go 1.21+

## progress

- tokens: Генерация и валидация JWT-токенов готова

## decision

- lib: Используем golang-jwt/jwt/v5

## open_question

- refresh: Нужно ли реализовать refresh-токены?
```

### `.memory/longterm.md`
```markdown
## profile

- name: Алексей, senior Go-разработчик
- company: Стартап, команда из 5 человек

## preference

- error_style: Предпочитает явные ошибки, без panic
- comments: Комментарии в коде на русском

## decision

- db: PostgreSQL для основной БД, Redis для кэша
- arch: Clean Architecture

## knowledge

- stack: Go 1.25, PostgreSQL 16, Docker
- project: E-commerce, микросервисы

## pattern

- testing: Всегда table-driven тесты
```

**Формат записи**: `- key: value` внутри секции `## category`. Парсинг: разбиваем файл по `## `, внутри каждой секции парсим строки `- key: value`.

## Шаги реализации

### 1. Пакет хранения памяти — `internal/memory/memory.go` (новый)

Отдельный пакет для чтения/записи md-файлов. Не зависит от `history`.

```go
package memory

type Entry struct {
    Key      string
    Value    string
    Category string
}

type FileStore struct {
    dir string // путь к папке .memory
}

func NewFileStore(dir string) *FileStore
func (fs *FileStore) LoadWorking() ([]Entry, error)       // парсит working.md
func (fs *FileStore) SaveWorking(entries []Entry) error    // перезаписывает working.md
func (fs *FileStore) ClearWorking() error                  // удаляет/очищает working.md
func (fs *FileStore) LoadLongTerm() ([]Entry, error)       // парсит longterm.md
func (fs *FileStore) SaveLongTerm(entries []Entry) error   // перезаписывает longterm.md
func (fs *FileStore) ClearLongTerm() error                 // удаляет/очищает longterm.md
```

Внутренние функции:
- `parseMarkdown(data []byte) []Entry` — парсит md-формат
- `renderMarkdown(entries []Entry) []byte` — генерирует md-формат
- `ensureDir()` — создаёт `.memory/` если не существует

### 2. Стратегия — `internal/strategy/memory_layers.go` (новый файл)

Реализует `ContextStrategy`. Основан на паттерне `sticky_facts.go`.

```go
type MemoryLayers struct {
    windowSize      int
    workingMemory   []memory.Entry
    longTermMemory  []memory.Entry
    classifierModel string
    memStore        *memory.FileStore
}
```

**Ключевые методы:**

- `Name()` → `"memory_layers"`
- `LoadState(store)` — загружает записи из `.memory/working.md` и `.memory/longterm.md`
- `LoadMessages(store)` → `store.LoadLast(windowSize)`
- `PrepareMessages(h)` — обрезает до `windowSize`
- `PrepareSystemExtra()` — формирует XML-блоки из in-memory записей
- `AfterResponse()` — вызывает LLM-классификатор, сохраняет результат в md-файлы, обрезает историю
- `Clear(store)` — очищает `working.md`, **не трогает** `longterm.md`

**LLM-классификатор** (`classifyAndStore`): после каждого обмена LLM решает, что сохранить.

JSON-ответ от LLM:
```json
{
  "working": {
    "set": [{"key": "auth", "value": "Реализовать JWT", "category": "goal"}],
    "remove": ["old_key"]
  },
  "long_term": {
    "set": [{"key": "name", "value": "Алексей", "category": "profile"}],
    "remove": ["outdated_key"]
  }
}
```

Операция `set` — upsert: если ключ существует в категории, обновляет; иначе добавляет. После применения операций — полная перезапись md-файлов.

**Публичные методы для REPL:**
- `GetWorkingMemory() []memory.Entry`
- `GetLongTermMemory() []memory.Entry`
- `AddWorkingEntry(category, key, value string) error`
- `AddLongTermEntry(category, key, value string) error`
- `RemoveWorkingEntry(key string) error`
- `RemoveLongTermEntry(key string) error`
- `ClearWorkingMemoryCmd() error`
- `ClearLongTermMemoryCmd() error`

### 3. Конфигурация — `internal/config/config.go`

- Добавить поле `ClassifierModel string` (env: `AGENT_CLASSIFIER_MODEL`)
- Добавить поле `MemoryDir string` (env: `AGENT_MEMORY_DIR`, default: `.memory`)
- Добавить `"memory_layers"` в `validStrategies`

### 4. Фабрика — `main.go`

- Добавить `"memory_layers"` в `validStrategies`
- Добавить case в `buildStrategy()`:
  ```go
  case "memory_layers":
      return strategy.NewMemoryLayers(cfg.WindowSize, cfg.ClassifierModel, cfg.MemoryDir)
  ```
- Обновить описание флага `-strategy`

### 5. Agent — `internal/agent/agent.go`

- **Не менять** `ClearHistory()` — он по-прежнему вызывает `store.Clear()` + `strategy.Clear()`. Стратегия memory_layers в `Clear()` очистит working.md, но не longterm.md.
- Добавить методы-делегаты для REPL (type assertion к `*strategy.MemoryLayers`):
  - `IsMemoryLayersStrategy() bool`
  - `GetWorkingMemory()`, `GetLongTermMemory()`
  - `AddWorkingMemory()`, `AddLongTermMemory()`
  - `RemoveWorkingMemory()`, `RemoveLongTermMemory()`
  - `ClearWorkingMemory()`, `ClearLongTermMemory()`

### 6. REPL — `internal/repl/repl.go`

**Новая команда `/memory`** с подкомандами:

| Команда | Описание |
|---------|----------|
| `/memory` | Обзор всех слоёв |
| `/memory working` | Показать рабочую память |
| `/memory longterm` | Показать долговременную память |
| `/memory add working <category> <key> <value>` | Ручное добавление |
| `/memory add longterm <category> <key> <value>` | Ручное добавление |
| `/memory rm working <key>` | Удалить из рабочей памяти |
| `/memory rm longterm <key>` | Удалить из долговременной |
| `/memory clear working` | Очистить рабочую память |
| `/memory clear longterm` | Очистить долговременную память |

Обновить `printHelp()` и `printBanner()` для `memory_layers`.

### 7. Визуализация — `internal/agent/context.go`

Добавить case `"memory_layers"` в `formatStrategyInfo()`.

## Файлы для изменения

| Файл | Действие |
|------|----------|
| `internal/memory/memory.go` | **Новый пакет** — FileStore для чтения/записи md-файлов |
| `internal/strategy/memory_layers.go` | **Новый файл** — стратегия с 3 слоями |
| `internal/config/config.go` | Добавить `ClassifierModel`, `MemoryDir`, `"memory_layers"` |
| `main.go` | Добавить в фабрику и валидацию |
| `internal/agent/agent.go` | Добавить методы-делегаты для REPL |
| `internal/agent/context.go` | Добавить форматирование для `memory_layers` |
| `internal/repl/repl.go` | Добавить `/memory` команды, обновить help/banner |

**Не изменяются:** `internal/history/history.go` — SQLite не затрагивается.

## Проверка

1. `go build -o agent main.go` — проект должен собираться
2. Запуск с `./agent -strategy memory_layers -window-size 20`:
   - Вести диалог, убедиться что LLM-классификатор создаёт `.memory/working.md` и `.memory/longterm.md`
   - `/memory` — записи распределены по слоям
   - `/clear` — longterm.md сохранился, working.md очищен
   - `/memory add working goal test Тестовая цель` — ручное добавление
   - `/memory rm longterm test_key` — ручное удаление
   - `/context` — визуализация стратегии
3. Перезапуск — longterm.md загружается, долговременная память восстановлена
4. Файлы `.memory/*.md` читаемы и редактируемы вручную

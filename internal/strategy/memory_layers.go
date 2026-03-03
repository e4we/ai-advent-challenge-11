package strategy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-11/internal/history"
	"ai-advent-challenge-11/internal/memory"
)

// MemoryLayers реализует стратегию с тремя слоями памяти:
// краткосрочная (in-memory messages), рабочая (.memory/working.md),
// долговременная (.memory/longterm.md).
type MemoryLayers struct {
	windowSize      int
	workingMemory   []memory.Entry
	longTermMemory  []memory.Entry
	classifierModel string
	memStore        *memory.FileStore
}

// NewMemoryLayers создаёт стратегию memory layers.
func NewMemoryLayers(windowSize int, classifierModel string, memoryDir string) *MemoryLayers {
	return &MemoryLayers{
		windowSize:      windowSize,
		classifierModel: classifierModel,
		memStore:        memory.NewFileStore(memoryDir),
	}
}

func (m *MemoryLayers) Name() string { return "memory_layers" }

// LoadState загружает рабочую и долговременную память из md-файлов.
func (m *MemoryLayers) LoadState(store *history.Store) error {
	working, err := m.memStore.LoadWorking()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: ошибка загрузки рабочей памяти: %v\n", err)
	}
	m.workingMemory = working

	longTerm, err := m.memStore.LoadLongTerm()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: ошибка загрузки долговременной памяти: %v\n", err)
	}
	m.longTermMemory = longTerm

	return nil
}

// LoadMessages загружает последние windowSize сообщений из БД.
func (m *MemoryLayers) LoadMessages(store *history.Store) ([]anthropic.MessageParam, error) {
	if store == nil {
		return nil, nil
	}
	return store.LoadLast(m.windowSize)
}

// PrepareMessages обрезает историю до windowSize.
func (m *MemoryLayers) PrepareMessages(h []anthropic.MessageParam) []anthropic.MessageParam {
	if len(h) > m.windowSize {
		return h[len(h)-m.windowSize:]
	}
	return h
}

// PrepareSystemExtra формирует XML-блоки с рабочей и долговременной памятью.
func (m *MemoryLayers) PrepareSystemExtra() string {
	var sb strings.Builder

	if len(m.longTermMemory) > 0 {
		sb.WriteString("<long_term_memory>\n")
		sb.WriteString(formatEntries(m.longTermMemory))
		sb.WriteString("</long_term_memory>")
	}

	if len(m.workingMemory) > 0 {
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString("<working_memory>\n")
		sb.WriteString(formatEntries(m.workingMemory))
		sb.WriteString("</working_memory>")
	}

	return sb.String()
}

// AfterResponse вызывает LLM-классификатор для обновления памяти и обрезает историю.
func (m *MemoryLayers) AfterResponse(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig, h []anthropic.MessageParam) []anthropic.MessageParam {
	if len(h) >= 2 {
		userMsg := h[len(h)-2]
		assistantMsg := h[len(h)-1]
		if err := m.classifyAndStore(ctx, client, cfg, userMsg, assistantMsg); err != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: ошибка классификации памяти: %v\n", err)
		}
	}

	if len(h) > m.windowSize {
		return h[len(h)-m.windowSize:]
	}
	return h
}

// Clear очищает рабочую память, но сохраняет долговременную.
func (m *MemoryLayers) Clear(store *history.Store) error {
	m.workingMemory = nil
	return m.memStore.ClearWorking()
}

// StrategyInfo возвращает информацию для визуализации.
func (m *MemoryLayers) StrategyInfo() StrategyDisplayInfo {
	return StrategyDisplayInfo{
		Name: "memory_layers",
		ExtraLines: []string{
			fmt.Sprintf("Рабочая память: %d записей, долговременная: %d записей, окно: %d сообщений",
				len(m.workingMemory), len(m.longTermMemory), m.windowSize),
		},
	}
}

// --- Публичные методы для REPL ---

// GetWorkingMemory возвращает записи рабочей памяти.
func (m *MemoryLayers) GetWorkingMemory() []memory.Entry {
	return m.workingMemory
}

// GetLongTermMemory возвращает записи долговременной памяти.
func (m *MemoryLayers) GetLongTermMemory() []memory.Entry {
	return m.longTermMemory
}

// AddWorkingEntry добавляет или обновляет запись в рабочей памяти.
func (m *MemoryLayers) AddWorkingEntry(category, key, value string) error {
	m.workingMemory = upsertEntry(m.workingMemory, category, key, value)
	return m.memStore.SaveWorking(m.workingMemory)
}

// AddLongTermEntry добавляет или обновляет запись в долговременной памяти.
func (m *MemoryLayers) AddLongTermEntry(category, key, value string) error {
	m.longTermMemory = upsertEntry(m.longTermMemory, category, key, value)
	return m.memStore.SaveLongTerm(m.longTermMemory)
}

// RemoveWorkingEntry удаляет запись из рабочей памяти по ключу.
func (m *MemoryLayers) RemoveWorkingEntry(key string) error {
	m.workingMemory = removeEntry(m.workingMemory, key)
	return m.memStore.SaveWorking(m.workingMemory)
}

// RemoveLongTermEntry удаляет запись из долговременной памяти по ключу.
func (m *MemoryLayers) RemoveLongTermEntry(key string) error {
	m.longTermMemory = removeEntry(m.longTermMemory, key)
	return m.memStore.SaveLongTerm(m.longTermMemory)
}

// ClearWorkingMemoryCmd полностью очищает рабочую память.
func (m *MemoryLayers) ClearWorkingMemoryCmd() error {
	m.workingMemory = nil
	return m.memStore.ClearWorking()
}

// ClearLongTermMemoryCmd полностью очищает долговременную память.
func (m *MemoryLayers) ClearLongTermMemoryCmd() error {
	m.longTermMemory = nil
	return m.memStore.ClearLongTerm()
}

// --- Внутренние методы ---

// classifyAndStore вызывает LLM для классификации информации из последнего обмена.
func (m *MemoryLayers) classifyAndStore(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig, userMsg, assistantMsg anthropic.MessageParam) error {
	prompt := fmt.Sprintf(`Проанализируй последний обмен репликами. Определи, какую информацию стоит сохранить в память.

Текущая рабочая память:
%s

Текущая долговременная память:
%s

Последнее сообщение пользователя:
%s

Ответ ассистента:
%s

Верни JSON-объект с операциями над памятью. Формат:
{
  "working": {
    "set": [{"key": "ключ", "value": "значение", "category": "категория"}],
    "remove": ["ключ_для_удаления"]
  },
  "long_term": {
    "set": [{"key": "ключ", "value": "значение", "category": "категория"}],
    "remove": ["ключ_для_удаления"]
  }
}

Правила:
- working: текущие цели (goal), ограничения (constraint), прогресс (progress), решения по задаче (decision), открытые вопросы (open_question)
- long_term: профиль пользователя (profile), предпочтения (preference), долгосрочные решения (decision), знания о стеке/проекте (knowledge), паттерны работы (pattern)
- set — upsert: обновляет если ключ существует, иначе добавляет
- remove — удаляет ключ из соответствующего слоя
- Если нечего сохранять, верни пустые массивы: {"working": {"set": [], "remove": []}, "long_term": {"set": [], "remove": []}}
- Ключи — краткие, описательные, на языке диалога
- Не дублируй информацию между слоями`,
		formatEntriesForPrompt(m.workingMemory),
		formatEntriesForPrompt(m.longTermMemory),
		extractMsgText(userMsg),
		extractMsgText(assistantMsg),
	)

	model := cfg.Model
	if m.classifierModel != "" {
		model = m.classifierModel
	}

	reqCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	resp, err := client.Messages.New(reqCtx, anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: 1024,
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
	})
	if err != nil {
		return err
	}

	responseText := extractResponseText(resp.Content)
	jsonStr := extractJSON(responseText)
	if jsonStr == "" {
		return nil
	}

	var ops classifierResponse
	if err := json.Unmarshal([]byte(jsonStr), &ops); err != nil {
		return fmt.Errorf("ошибка парсинга ответа классификатора: %w", err)
	}

	// Применяем операции к рабочей памяти
	for _, e := range ops.Working.Set {
		m.workingMemory = upsertEntry(m.workingMemory, e.Category, e.Key, e.Value)
	}
	for _, key := range ops.Working.Remove {
		m.workingMemory = removeEntry(m.workingMemory, key)
	}

	// Применяем операции к долговременной памяти
	for _, e := range ops.LongTerm.Set {
		m.longTermMemory = upsertEntry(m.longTermMemory, e.Category, e.Key, e.Value)
	}
	for _, key := range ops.LongTerm.Remove {
		m.longTermMemory = removeEntry(m.longTermMemory, key)
	}

	// Сохраняем в файлы
	if err := m.memStore.SaveWorking(m.workingMemory); err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить рабочую память: %v\n", err)
	}
	if err := m.memStore.SaveLongTerm(m.longTermMemory); err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить долговременную память: %v\n", err)
	}

	return nil
}

// --- Типы ответа LLM-классификатора ---

type classifierResponse struct {
	Working  memoryOps `json:"working"`
	LongTerm memoryOps `json:"long_term"`
}

type memoryOps struct {
	Set    []entryOp `json:"set"`
	Remove []string  `json:"remove"`
}

type entryOp struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Category string `json:"category"`
}

// --- Утилиты ---

// upsertEntry обновляет существующую запись по ключу в категории или добавляет новую.
func upsertEntry(entries []memory.Entry, category, key, value string) []memory.Entry {
	for i, e := range entries {
		if e.Key == key && e.Category == category {
			entries[i].Value = value
			return entries
		}
	}
	return append(entries, memory.Entry{Key: key, Value: value, Category: category})
}

// removeEntry удаляет запись по ключу (из любой категории).
func removeEntry(entries []memory.Entry, key string) []memory.Entry {
	result := make([]memory.Entry, 0, len(entries))
	for _, e := range entries {
		if e.Key != key {
			result = append(result, e)
		}
	}
	return result
}

// formatEntries форматирует записи для XML-блока в system prompt.
func formatEntries(entries []memory.Entry) string {
	// Группируем по категориям
	categories := make(map[string][]memory.Entry)
	var catOrder []string
	for _, e := range entries {
		if _, exists := categories[e.Category]; !exists {
			catOrder = append(catOrder, e.Category)
		}
		categories[e.Category] = append(categories[e.Category], e)
	}

	var sb strings.Builder
	for _, cat := range catOrder {
		sb.WriteString("[")
		sb.WriteString(cat)
		sb.WriteString("]\n")
		for _, e := range categories[cat] {
			sb.WriteString("- ")
			sb.WriteString(e.Key)
			sb.WriteString(": ")
			sb.WriteString(e.Value)
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

// formatEntriesForPrompt форматирует записи для промпта классификатора.
func formatEntriesForPrompt(entries []memory.Entry) string {
	if len(entries) == 0 {
		return "(пусто)"
	}

	categories := make(map[string][]memory.Entry)
	var catOrder []string
	for _, e := range entries {
		if _, exists := categories[e.Category]; !exists {
			catOrder = append(catOrder, e.Category)
		}
		categories[e.Category] = append(categories[e.Category], e)
	}
	sort.Strings(catOrder)

	var sb strings.Builder
	for _, cat := range catOrder {
		sb.WriteString("## ")
		sb.WriteString(cat)
		sb.WriteString("\n")
		for _, e := range categories[cat] {
			sb.WriteString("- ")
			sb.WriteString(e.Key)
			sb.WriteString(": ")
			sb.WriteString(e.Value)
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

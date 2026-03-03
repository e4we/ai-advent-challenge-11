#!/bin/bash
set -e

# Тестирование стратегии memory_layers на сценарии из ~10 сообщений.
# Проверяет распределение информации по 3 слоям памяти:
# краткосрочная (in-memory), рабочая (.memory/working.md), долговременная (.memory/longterm.md).
# Маленькое окно (5) вынуждает стратегию компенсировать потерю контекста через memory-слои.

# 1. Сборка бинаря
echo "Сборка agent.exe..."
go build -o agent.exe main.go
echo "Сборка завершена."

# 2. Подготовка директорий
RESULTS_DIR="test-results-memory"
MEMORY_DIR=".memory-test"

rm -rf "$RESULTS_DIR" "$MEMORY_DIR"
mkdir -p "$RESULTS_DIR" "$MEMORY_DIR"

DB_PATH="$RESULTS_DIR/memory_layers.db"
OUTPUT="$RESULTS_DIR/memory_layers.txt"

echo ""
echo "=== Тестирование стратегии: memory_layers ==="
echo "  Окно: 5, память: $MEMORY_DIR"
echo ""

# 3. Сценарий: ~10 сообщений + команды просмотра памяти + /context + /stats + /exit
# Порядок сообщений спроектирован для проверки классификации:
#   1-2: долгосрочные предпочтения (профиль, стек) → longterm
#   3-4: текущие цели и ограничения → working
#   5-7: детали реализации → working (решения, прогресс)
#   8:   проверка retrieval — вспоминание ранних требований
#   9:   итоговый запрос
#   10+: команды просмотра памяти
{
    # Долгосрочные предпочтения → longterm
    echo "Я Go-разработчик, предпочитаю чистую архитектуру и PostgreSQL. Всегда использую structured logging (slog)."
    echo "Мой стек: Go 1.22, chi router, sqlx для БД, Docker для деплоя. Предпочитаю минимальные зависимости."

    # Текущие цели и ограничения → working
    echo "Сейчас нужно разработать REST API для управления задачами (todo-list). Дедлайн — 2 недели."
    echo "Ограничения: не использовать ORM, только чистый SQL через sqlx. Обязательна JWT-аутентификация."

    # Детали реализации → working
    echo "Каждая задача: id (UUID), title, description, status (new/in_progress/done), priority (1-5), created_at, updated_at."
    echo "Нужны CRUD-эндпоинты: POST /tasks, GET /tasks, GET /tasks/{id}, PUT /tasks/{id}, DELETE /tasks/{id}. Плюс фильтрация по status и priority."
    echo "Решили использовать middleware-цепочку: logging → auth → rate-limit → handler. Rate limit: 100 req/min на пользователя."

    # Проверка retrieval — ранние сообщения уже за пределами окна (5)
    echo "Напомни, какой стек и БД мы выбрали в самом начале? И какие у меня предпочтения по архитектуре?"

    # Итоговый запрос
    echo "Составь краткий список всех технических требований и решений, которые мы обсуждали."

    # Команды просмотра памяти
    echo "/memory"
    echo "/memory working"
    echo "/memory longterm"

    # Контекст и статистика
    echo "/context"
    echo "/stats"
    echo "/exit"
} | env AGENT_DB_PATH="$DB_PATH" AGENT_MEMORY_DIR="$MEMORY_DIR" \
    ./agent.exe -strategy memory_layers -window-size 5 -no-streaming -max-tokens 256 \
    > "$OUTPUT" 2>&1

echo "  → Лог: $OUTPUT"

# 4. Финальный отчёт
echo ""
echo "=== Результаты ==="
echo ""

# Содержимое файлов памяти
if [ -f "$MEMORY_DIR/working.md" ]; then
    echo "--- Рабочая память ($MEMORY_DIR/working.md) ---"
    cat "$MEMORY_DIR/working.md"
    echo ""
else
    echo "--- Рабочая память: файл не создан ---"
fi

if [ -f "$MEMORY_DIR/longterm.md" ]; then
    echo "--- Долговременная память ($MEMORY_DIR/longterm.md) ---"
    cat "$MEMORY_DIR/longterm.md"
    echo ""
else
    echo "--- Долговременная память: файл не создан ---"
fi

echo ""
echo "=== Тестирование memory_layers завершено ==="
echo "Файлы:"
ls -la "$RESULTS_DIR/"
echo ""
ls -la "$MEMORY_DIR/"

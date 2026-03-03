package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Entry — одна запись памяти: категория + ключ + значение.
type Entry struct {
	Key      string
	Value    string
	Category string
}

// FileStore управляет чтением/записью md-файлов памяти.
type FileStore struct {
	dir string // путь к папке .memory
}

const (
	workingFile  = "working.md"
	longtermFile = "longterm.md"
)

// NewFileStore создаёт хранилище памяти в указанной директории.
func NewFileStore(dir string) *FileStore {
	return &FileStore{dir: dir}
}

// LoadWorking загружает записи из working.md.
func (fs *FileStore) LoadWorking() ([]Entry, error) {
	return fs.loadFile(workingFile)
}

// SaveWorking перезаписывает working.md.
func (fs *FileStore) SaveWorking(entries []Entry) error {
	return fs.saveFile(workingFile, entries)
}

// ClearWorking очищает working.md (перезаписывает пустым содержимым).
func (fs *FileStore) ClearWorking() error {
	return fs.saveFile(workingFile, nil)
}

// LoadLongTerm загружает записи из longterm.md.
func (fs *FileStore) LoadLongTerm() ([]Entry, error) {
	return fs.loadFile(longtermFile)
}

// SaveLongTerm перезаписывает longterm.md.
func (fs *FileStore) SaveLongTerm(entries []Entry) error {
	return fs.saveFile(longtermFile, entries)
}

// ClearLongTerm очищает longterm.md.
func (fs *FileStore) ClearLongTerm() error {
	return fs.saveFile(longtermFile, nil)
}

// loadFile читает и парсит md-файл.
func (fs *FileStore) loadFile(name string) ([]Entry, error) {
	path := filepath.Join(fs.dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("ошибка чтения %s: %w", name, err)
	}
	return parseMarkdown(data), nil
}

// saveFile рендерит записи в md и записывает файл.
func (fs *FileStore) saveFile(name string, entries []Entry) error {
	if err := fs.ensureDir(); err != nil {
		return err
	}
	path := filepath.Join(fs.dir, name)
	data := renderMarkdown(entries)
	return os.WriteFile(path, data, 0644)
}

// ensureDir создаёт директорию .memory/ если не существует.
func (fs *FileStore) ensureDir() error {
	return os.MkdirAll(fs.dir, 0755)
}

// parseMarkdown разбирает md-файл формата:
//
//	## category
//	- key: value
//	- key: value
func parseMarkdown(data []byte) []Entry {
	var entries []Entry
	text := string(data)

	// Разбиваем по ## заголовкам
	sections := strings.Split(text, "\n## ")
	for i, section := range sections {
		section = strings.TrimSpace(section)
		if section == "" {
			continue
		}

		// Первая секция может начинаться с ## (без \n перед ней)
		if i == 0 {
			section = strings.TrimPrefix(section, "## ")
		}

		lines := strings.SplitN(section, "\n", 2)
		if len(lines) == 0 {
			continue
		}
		category := strings.TrimSpace(lines[0])
		if category == "" {
			continue
		}

		if len(lines) < 2 {
			continue
		}

		// Парсим строки вида "- key: value"
		for _, line := range strings.Split(lines[1], "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "- ") {
				continue
			}
			line = strings.TrimPrefix(line, "- ")
			colonIdx := strings.Index(line, ": ")
			if colonIdx < 0 {
				continue
			}
			key := strings.TrimSpace(line[:colonIdx])
			value := strings.TrimSpace(line[colonIdx+2:])
			if key == "" {
				continue
			}
			entries = append(entries, Entry{
				Key:      key,
				Value:    value,
				Category: category,
			})
		}
	}

	return entries
}

// renderMarkdown генерирует md-файл из записей.
func renderMarkdown(entries []Entry) []byte {
	if len(entries) == 0 {
		return nil
	}

	// Группируем по категориям, сохраняя порядок появления
	type catEntries struct {
		name    string
		entries []Entry
	}

	seen := make(map[string]int)
	var groups []catEntries

	for _, e := range entries {
		if idx, ok := seen[e.Category]; ok {
			groups[idx].entries = append(groups[idx].entries, e)
		} else {
			seen[e.Category] = len(groups)
			groups = append(groups, catEntries{name: e.Category, entries: []Entry{e}})
		}
	}

	var sb strings.Builder
	for i, g := range groups {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString("## ")
		sb.WriteString(g.name)
		sb.WriteString("\n\n")

		// Сортируем записи внутри категории по ключу для стабильности
		sort.Slice(g.entries, func(a, b int) bool {
			return g.entries[a].Key < g.entries[b].Key
		})

		for _, e := range g.entries {
			sb.WriteString("- ")
			sb.WriteString(e.Key)
			sb.WriteString(": ")
			sb.WriteString(e.Value)
			sb.WriteString("\n")
		}
	}

	return []byte(sb.String())
}

package main

import (
	"bufio"
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/valyala/fasthttp"
)

//go:embed templates/*.html
var templateFS embed.FS

// FieldValidator выполняет валидацию полей
type FieldValidator struct{}

type FilterRequest struct {
	StartTime  string   `json:"start_time"`
	EndTime    string   `json:"end_time"`
	Levels     []string `json:"levels"`
	SearchText string   `json:"search_text"`
}

type LogEntry struct {
	Timestamp string                 `json:"timestamp"`
	Level     string                 `json:"level"`
	Source    string                 `json:"source"`
	Message   string                 `json:"message"`
	Fields    map[string]interface{} `json:"fields,omitempty"`
}

func NewFieldValidator() *FieldValidator {
	return &FieldValidator{}
}

func (v *FieldValidator) ValidateAndSanitize(fields map[string]interface{}) (map[string]interface{}, error) {
	// Если валидация выключена или нет конфигурации полей, возвращаем как есть
	if !config.StrictFieldValidation || len(config.FieldsConfig) == 0 {
		return fields, nil
	}

	result := make(map[string]interface{})
	var errors []string

	for key, value := range fields {
		fieldConfig, exists := config.FieldsConfig[key]

		if !exists {
			// Поле отсутствует в справочнике
			action := config.DefaultUnknownAction

			switch action {
			case "reject":
				return nil, fmt.Errorf("неизвестное поле '%s' отклонено (справочник полей)", key)
			case "drop":
				continue // просто игнорируем поле
			case "keep":
				fallthrough
			default:
				// Сохраняем как есть или с префиксом
				if config.UnknownPrefix != "" {
					newKey := config.UnknownPrefix + key
					result[newKey] = value
					log.Printf("[VALIDATOR] Поле '%s' сохранено как '%s'", key, newKey)
				} else {
					result[key] = value
				}
			}
			continue
		}

		// Проверяем тип поля
		validatedValue, err := v.validateType(value, fieldConfig.Type, key)
		if err != nil {
			if fieldConfig.Required {
				return nil, fmt.Errorf("поле '%s' обязательно: %w", key, err)
			}
			// Если поле не обязательное, пропускаем его (не добавляем в результат)
			log.Printf("[VALIDATOR] Поле '%s' пропущено из-за несоответствия типа: %v", key, err)
			continue
		}

		result[key] = validatedValue
	}

	// Проверяем наличие обязательных полей
	for key, fieldConfig := range config.FieldsConfig {
		if fieldConfig.Required {
			if _, exists := result[key]; !exists {
				// Проверяем в оригинальных полях
				if _, exists := fields[key]; !exists {
					errors = append(errors, fmt.Sprintf("обязательное поле '%s' отсутствует", key))
				}
			}
		}
	}

	if len(errors) > 0 {
		return nil, fmt.Errorf("ошибки валидации: %s", strings.Join(errors, "; "))
	}

	return result, nil
}

func (v *FieldValidator) validateType(value interface{}, expectedType FieldType, fieldName string) (interface{}, error) {
	switch expectedType {
	case FieldTypeString:
		switch v := value.(type) {
		case string:
			return v, nil
		case float64, int, int64:
			return fmt.Sprintf("%v", v), nil
		case bool:
			return fmt.Sprintf("%t", v), nil
		default:
			return nil, fmt.Errorf("ожидается строка, получен %T", value)
		}

	case FieldTypeInteger:
		switch v := value.(type) {
		case float64:
			if v == float64(int64(v)) {
				return int64(v), nil
			}
			return nil, fmt.Errorf("значение %v не является целым числом", v)
		case int:
			return int64(v), nil
		case int64:
			return v, nil
		case string:
			if intVal, err := strconv.ParseInt(v, 10, 64); err == nil {
				return intVal, nil
			}
			return nil, fmt.Errorf("не удалось преобразовать '%s' в целое число", v)
		default:
			return nil, fmt.Errorf("ожидается целое число, получен %T", value)
		}

	case FieldTypeFloat:
		switch v := value.(type) {
		case float64:
			return v, nil
		case int:
			return float64(v), nil
		case int64:
			return float64(v), nil
		case string:
			if floatVal, err := strconv.ParseFloat(v, 64); err == nil {
				return floatVal, nil
			}
			return nil, fmt.Errorf("не удалось преобразовать '%s' в число с плавающей точкой", v)
		default:
			return nil, fmt.Errorf("ожидается число с плавающей точкой, получен %T", value)
		}

	case FieldTypeBoolean:
		switch v := value.(type) {
		case bool:
			return v, nil
		case string:
			lowerV := strings.ToLower(v)
			if lowerV == "true" || lowerV == "1" {
				return true, nil
			}
			if lowerV == "false" || lowerV == "0" {
				return false, nil
			}
			return nil, fmt.Errorf("не удалось преобразовать '%s' в логическое значение (ожидается true/false/1/0)", v)
		case float64:
			return v != 0, nil
		case int, int64:
			val := reflect.ValueOf(v).Int()
			return val != 0, nil
		default:
			return nil, fmt.Errorf("ожидается логическое значение, получен %T", value)
		}

	default:
		return nil, fmt.Errorf("неизвестный тип '%s' для поля '%s'", expectedType, fieldName)
	}
}

func handleIndex(ctx *fasthttp.RequestCtx) {
	tmpl, err := template.ParseFS(templateFS, "templates/index.html")
	if err != nil {
		ctx.Error("Ошибка загрузки шаблона", fasthttp.StatusInternalServerError)
		return
	}
	ctx.SetContentType("text/html; charset=utf-8")
	if err := tmpl.Execute(ctx, nil); err != nil {
		log.Printf("[ERROR] Ошибка выполнения шаблона: %v", err)
	}
}

func handleLogs(ctx *fasthttp.RequestCtx) {
	if !ctx.IsPost() {
		ctx.Error("Метод не поддерживается", fasthttp.StatusMethodNotAllowed)
		return
	}

	body := ctx.PostBody()

	var testJson interface{}
	if err := json.Unmarshal(body, &testJson); err != nil {
		ctx.Error("Неверный формат JSON", fasthttp.StatusBadRequest)
		return
	}

	validator := NewFieldValidator()
	isArray := len(body) > 0 && body[0] == '['

	if isArray {
		var entries []LogEntry
		if err := json.Unmarshal(body, &entries); err != nil {
			ctx.Error("Неверный формат массива JSON", fasthttp.StatusBadRequest)
			return
		}

		// Валидация и whitelist проверка
		for i, entry := range entries {
			// Валидация полей
			validatedFields, err := validator.ValidateAndSanitize(entry.Fields)
			if err != nil {
				ctx.Error(fmt.Sprintf("Ошибка валидации полей в записи %d: %v", i, err),
					fasthttp.StatusBadRequest)
				return
			}
			entries[i].Fields = validatedFields

			// Проверка источника
			if config.AuthMode == "whitelist" {
				allowed := false
				for _, src := range config.AllowedSources {
					if src == entry.Source {
						allowed = true
						break
					}
				}
				if !allowed {
					ctx.Error("Источник не авторизован", fasthttp.StatusForbidden)
					return
				}
			}
		}

		// Запись валидированных записей
		for _, entry := range entries {
			compactBody, err := json.Marshal(entry)
			if err != nil {
				continue
			}
			if err := writeBuffer.Append(compactBody); err != nil {
				ctx.Error("Ошибка записи", fasthttp.StatusInternalServerError)
				return
			}
		}
	} else {
		var entry LogEntry
		if err := json.Unmarshal(body, &entry); err != nil {
			ctx.Error("Неверный формат JSON", fasthttp.StatusBadRequest)
			return
		}

		// Валидация полей
		validatedFields, err := validator.ValidateAndSanitize(entry.Fields)
		if err != nil {
			ctx.Error(fmt.Sprintf("Ошибка валидации полей: %v", err),
				fasthttp.StatusBadRequest)
			return
		}
		entry.Fields = validatedFields

		// Проверка источника
		if config.AuthMode == "whitelist" {
			allowed := false
			for _, src := range config.AllowedSources {
				if src == entry.Source {
					allowed = true
					break
				}
			}
			if !allowed {
				ctx.Error("Источник не авторизован", fasthttp.StatusForbidden)
				return
			}
		}

		compactBody, err := json.Marshal(entry)
		if err != nil {
			ctx.Error("Ошибка форматирования JSON", fasthttp.StatusInternalServerError)
			return
		}
		if err := writeBuffer.Append(compactBody); err != nil {
			ctx.Error("Ошибка записи", fasthttp.StatusInternalServerError)
			return
		}
	}

	ctx.SetStatusCode(fasthttp.StatusOK)
	ctx.Write([]byte(`{"status":"ok"}`))
}
func handleFilter(ctx *fasthttp.RequestCtx) {
	startTimeAll := time.Now()

	if !ctx.IsPost() {
		ctx.Error("Метод не поддерживается", fasthttp.StatusMethodNotAllowed)
		return
	}

	var req FilterRequest
	if err := json.Unmarshal(ctx.PostBody(), &req); err != nil {
		log.Printf("[ОШИБКА] Неверный формат запроса: %v, IP: %s", err, ctx.RemoteAddr())
		ctx.Error("Неверный формат запроса", fasthttp.StatusBadRequest)
		return
	}

	startTime, err := time.Parse(time.RFC3339, req.StartTime)
	if err != nil {
		msg := fmt.Sprintf("Неверный формат start_time: %s. Ожидается формат RFC3339", req.StartTime)
		log.Printf("[ОШИБКА] %s, IP: %s", msg, ctx.RemoteAddr())
		ctx.Error(msg, fasthttp.StatusBadRequest)
		return
	}

	endTime, err := time.Parse(time.RFC3339, req.EndTime)
	if err != nil {
		msg := fmt.Sprintf("Неверный формат end_time: %s. Ожидается формат RFC3339", req.EndTime)
		log.Printf("[ОШИБКА] %s, IP: %s", msg, ctx.RemoteAddr())
		ctx.Error(msg, fasthttp.StatusBadRequest)
		return
	}

	if startTime.After(endTime) {
		msg := fmt.Sprintf("Начало периода (%s) не может быть позже окончания периода (%s)", req.StartTime, req.EndTime)
		log.Printf("[ОШИБКА] %s, IP: %s", msg, ctx.RemoteAddr())
		ctx.Error(msg, fasthttp.StatusBadRequest)
		return
	}

	levelMap := make(map[string]bool)
	for _, l := range req.Levels {
		levelMap[l] = true
	}

	entries, err := searchLogs(startTime, endTime, levelMap, req.SearchText)
	if err != nil {
		log.Printf("[ОШИБКА] Поиск логов: %v, IP: %s", err, ctx.RemoteAddr())
		ctx.Error("Ошибка выполнения поиска", fasthttp.StatusInternalServerError)
		return
	}

	duration := time.Since(startTimeAll)

	sort.Slice(entries, func(i, j int) bool {
		ti, _ := time.Parse(time.RFC3339, entries[i].Timestamp)
		tj, _ := time.Parse(time.RFC3339, entries[j].Timestamp)
		return ti.After(tj)
	})

	page := 1
	pageSize := 100
	sortBy := string(ctx.QueryArgs().Peek("sort_by"))
	sortOrder := string(ctx.QueryArgs().Peek("sort_order"))
	if sortOrder == "" {
		sortOrder = "desc"
	}

	if p := string(ctx.QueryArgs().Peek("page")); p != "" {
		fmt.Sscanf(p, "%d", &page)
	}
	if ps := string(ctx.QueryArgs().Peek("page_size")); ps != "" {
		fmt.Sscanf(ps, "%d", &pageSize)
	}
	if page < 1 {
		page = 1
	}

	if sortBy != "" {
		switch sortBy {
		case "timestamp":
			sort.Slice(entries, func(i, j int) bool {
				ti, _ := time.Parse(time.RFC3339, entries[i].Timestamp)
				tj, _ := time.Parse(time.RFC3339, entries[j].Timestamp)
				if sortOrder == "desc" {
					return ti.After(tj)
				}
				return ti.Before(tj)
			})
		case "level":
			levelOrder := map[string]int{"ERROR": 1, "WARNING": 2, "INFO": 3, "DEBUG": 4}
			sort.Slice(entries, func(i, j int) bool {
				if sortOrder == "desc" {
					return levelOrder[entries[i].Level] > levelOrder[entries[j].Level]
				}
				return levelOrder[entries[i].Level] < levelOrder[entries[j].Level]
			})
		case "source":
			sort.Slice(entries, func(i, j int) bool {
				if sortOrder == "desc" {
					return entries[i].Source > entries[j].Source
				}
				return entries[i].Source < entries[j].Source
			})
		}
	}

	total := len(entries)

	if pageSize == -1 {
		response := map[string]interface{}{
			"data":        entries,
			"total":       total,
			"page":        1,
			"page_size":   total,
			"total_pages": 1,
			"sort_by":     sortBy,
			"sort_order":  sortOrder,
		}

		log.Printf("[ПОИСК] IP: %s, интервал: %s - %s, уровни: %v, текст: \"%s\", найдено: %d, страница: 1/1, сортировка: %s %s, время: %.3f сек",
			ctx.RemoteAddr(),
			req.StartTime,
			req.EndTime,
			req.Levels,
			req.SearchText,
			total,
			sortBy,
			sortOrder,
			duration.Seconds(),
		)

		ctx.SetContentType("application/json; charset=utf-8")
		json.NewEncoder(ctx).Encode(response)
		return
	}

	if pageSize < 1 {
		pageSize = 100
	}
	if pageSize > 1000 {
		pageSize = 1000
	}

	startIdx := (page - 1) * pageSize
	endIdx := startIdx + pageSize
	if startIdx >= total {
		startIdx = 0
		endIdx = 0
	}
	if endIdx > total {
		endIdx = total
	}

	var paginatedEntries []LogEntry
	if startIdx < total {
		paginatedEntries = entries[startIdx:endIdx]
	} else {
		paginatedEntries = []LogEntry{}
	}

	totalPages := (total + pageSize - 1) / pageSize
	if totalPages == 0 {
		totalPages = 1
	}

	response := map[string]interface{}{
		"data":        paginatedEntries,
		"total":       total,
		"page":        page,
		"page_size":   pageSize,
		"total_pages": totalPages,
		"sort_by":     sortBy,
		"sort_order":  sortOrder,
	}

	log.Printf("[ПОИСК] IP: %s, интервал: %s - %s, уровни: %v, текст: \"%s\", найдено: %d, страница: %d/%d, сортировка: %s %s, время: %.3f сек",
		ctx.RemoteAddr(),
		req.StartTime,
		req.EndTime,
		req.Levels,
		req.SearchText,
		total,
		page,
		totalPages,
		sortBy,
		sortOrder,
		duration.Seconds(),
	)

	ctx.SetContentType("application/json; charset=utf-8")
	json.NewEncoder(ctx).Encode(response)
}

func handleStatus(ctx *fasthttp.RequestCtx) {
	meta := writeBuffer.GetMeta()
	status := map[string]interface{}{
		"current_file_size": meta.CurrentSize,
		"archive_dir":       config.ArchiveDir,
		"current_dir":       config.CurrentDir,
		"max_file_size_mb":  config.MaxFileSizeMB,
		"workers_count":     config.WorkersCount,
		"auth_mode":         config.AuthMode,
	}

	ctx.SetContentType("application/json; charset=utf-8")
	json.NewEncoder(ctx).Encode(status)
}
func handleListArchives(ctx *fasthttp.RequestCtx) {
	indexPath := filepath.Join(config.ArchiveDir, "index.json")
	data, err := os.ReadFile(indexPath)
	if err != nil {
		ctx.Error("Ошибка чтения индекса", fasthttp.StatusInternalServerError)
		return
	}

	ctx.SetContentType("application/json; charset=utf-8")
	ctx.Write(data)
}

func handleExport(ctx *fasthttp.RequestCtx) {
	startTimeAll := time.Now()

	if !ctx.IsPost() {
		ctx.Error("Метод не поддерживается", fasthttp.StatusMethodNotAllowed)
		return
	}

	var req FilterRequest
	if err := json.Unmarshal(ctx.PostBody(), &req); err != nil {
		ctx.Error("Неверный формат запроса", fasthttp.StatusBadRequest)
		return
	}

	startTime, err := time.Parse(time.RFC3339, req.StartTime)
	if err != nil {
		ctx.Error("Неверный формат start_time", fasthttp.StatusBadRequest)
		return
	}

	endTime, err := time.Parse(time.RFC3339, req.EndTime)
	if err != nil {
		ctx.Error("Неверный формат end_time", fasthttp.StatusBadRequest)
		return
	}

	if startTime.After(endTime) {
		ctx.Error("start_time не может быть позже end_time", fasthttp.StatusBadRequest)
		return
	}

	levelMap := make(map[string]bool)
	for _, l := range req.Levels {
		levelMap[l] = true
	}

	entries, err := searchLogs(startTime, endTime, levelMap, req.SearchText)
	if err != nil {
		log.Printf("[ОШИБКА] Экспорт логов: %v, IP: %s", err, ctx.RemoteAddr())
		ctx.Error("Ошибка экспорта", fasthttp.StatusInternalServerError)
		return
	}

	duration := time.Since(startTimeAll)

	log.Printf("[ЭКСПОРТ] IP: %s, интервал: %s - %s, уровни: %v, текст: \"%s\", экспортировано: %d, время: %.3f сек",
		ctx.RemoteAddr(),
		req.StartTime,
		req.EndTime,
		req.Levels,
		req.SearchText,
		len(entries),
		duration.Seconds(),
	)

	ctx.SetContentType("application/json; charset=utf-8")
	ctx.Response.Header.Set("Content-Disposition", "attachment; filename=export.json")
	json.NewEncoder(ctx).Encode(entries)
}

func handleDiskUsage(ctx *fasthttp.RequestCtx) {
	var totalSize int64 = 0

	currentSize := getDirSize(config.CurrentDir)
	archiveSize := getDirSize(config.ArchiveDir)
	totalSize = currentSize + archiveSize

	response := map[string]interface{}{
		"current_dir_size": currentSize,
		"archive_dir_size": archiveSize,
		"total_size":       totalSize,
		"total_size_mb":    float64(totalSize) / (1024 * 1024),
	}

	ctx.SetContentType("application/json; charset=utf-8")
	json.NewEncoder(ctx).Encode(response)
}

func handleQueueSize(ctx *fasthttp.RequestCtx) {
	queueSize := len(compressQueue)

	response := map[string]interface{}{
		"queue_size": queueSize,
	}

	ctx.SetContentType("application/json; charset=utf-8")
	json.NewEncoder(ctx).Encode(response)
}

func handleLastTimestamp(ctx *fasthttp.RequestCtx) {
	meta := writeBuffer.GetMeta()
	lastTs := meta.LastTimestamp
	if lastTs == "" {
		lastTs = "Нет записей"
	} else {
		if t, err := time.Parse(time.RFC3339, lastTs); err == nil {
			lastTs = t.Format("2006-01-02 15:04:05")
		}
	}

	response := map[string]interface{}{
		"last_timestamp": lastTs,
	}

	ctx.SetContentType("application/json; charset=utf-8")
	json.NewEncoder(ctx).Encode(response)
}

func searchLogs(start, end time.Time, levels map[string]bool, searchText string) ([]LogEntry, error) {
	var results []LogEntry

	currentPath := filepath.Join(config.CurrentDir, "logs_current.json")
	if entries, err := readFileWithFilter(currentPath, start, end, levels, searchText); err == nil {
		results = append(results, entries...)
	}

	archives := queryIndex(start, end)
	for _, archive := range archives {
		archivePath := filepath.Join(config.ArchiveDir, archive)
		entries, err := readArchiveWithFilter(archivePath, start, end, levels, searchText)
		if err == nil {
			results = append(results, entries...)
		}
	}

	return results, nil
}

func readFileWithFilter(filePath string, start, end time.Time, levels map[string]bool, searchText string) ([]LogEntry, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var results []LogEntry
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var entry LogEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}

		ts, err := time.Parse(time.RFC3339, entry.Timestamp)
		if err != nil {
			continue
		}

		if ts.Before(start) || ts.After(end) {
			continue
		}

		if len(levels) > 0 && !levels[entry.Level] {
			continue
		}

		if searchText != "" && !strings.Contains(strings.ToLower(entry.Message), strings.ToLower(searchText)) {
			continue
		}

		results = append(results, entry)
	}

	return results, nil
}

func readArchiveWithFilter(archivePath string, start, end time.Time, levels map[string]bool, searchText string) ([]LogEntry, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer gzReader.Close()

	var results []LogEntry
	scanner := bufio.NewScanner(gzReader)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var entry LogEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}

		ts, err := time.Parse(time.RFC3339, entry.Timestamp)
		if err != nil {
			continue
		}

		if ts.Before(start) || ts.After(end) {
			continue
		}

		if len(levels) > 0 && !levels[entry.Level] {
			continue
		}

		if searchText != "" && !strings.Contains(strings.ToLower(entry.Message), strings.ToLower(searchText)) {
			continue
		}

		results = append(results, entry)
	}

	return results, nil
}

func getDirSize(path string) int64 {
	var size int64 = 0
	err := filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			size += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0
	}
	return size
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

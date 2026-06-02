package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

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

func handleIndex(w http.ResponseWriter, r *http.Request) {
	tmpl, err := template.ParseFiles("templates/index.html")
	if err != nil {
		http.Error(w, "Ошибка загрузки шаблона", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tmpl.Execute(w, nil)
}

func handleLogs(w http.ResponseWriter, r *http.Request) {
	log.Printf("[DEBUG] === НАЧАЛО ОБРАБОТКИ ЛОГА ===")
	log.Printf("[DEBUG] Метод: %s", r.Method)
	log.Printf("[DEBUG] Content-Length: %d", r.ContentLength)
	log.Printf("[DEBUG] RemoteAddr: %s", r.RemoteAddr)

	if r.Method != http.MethodPost {
		log.Printf("[DEBUG] ОШИБКА: метод не POST, а %s", r.Method)
		http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed)
		return
	}

	body := make([]byte, r.ContentLength)
	n, err := r.Body.Read(body)
	log.Printf("[DEBUG] Прочитано байт: %d", n)
	if err != nil && err.Error() != "EOF" {
		log.Printf("[DEBUG] ОШИБКА чтения тела: %v", err)
	}
	defer r.Body.Close()

	log.Printf("[DEBUG] Тело запроса (первые 500 байт): %s", string(body[:min(len(body), 500)]))

	// Проверка валидности JSON
	var testJson interface{}
	if err := json.Unmarshal(body, &testJson); err != nil {
		log.Printf("[DEBUG] ОШИБКА: тело не является валидным JSON: %v", err)
		http.Error(w, "Неверный формат JSON", http.StatusBadRequest)
		return
	}
	log.Printf("[DEBUG] JSON валиден")

	// Определяем, массив это или объект
	isArray := len(body) > 0 && body[0] == '['
	log.Printf("[DEBUG] Это массив? %v", isArray)

	// ВАЖНО: Разбиваем массив на отдельные объекты
	if isArray {
		var entries []LogEntry
		if err := json.Unmarshal(body, &entries); err != nil {
			log.Printf("[DEBUG] ОШИБКА распарса массива: %v", err)
			http.Error(w, "Неверный формат массива JSON", http.StatusBadRequest)
			return
		}
		log.Printf("[DEBUG] Получен массив из %d объектов", len(entries))

		// Проверка авторизации для первого элемента (можно для всех, но это накладно)
		if config.AuthMode == "whitelist" && len(entries) > 0 {
			allowed := false
			for _, src := range config.AllowedSources {
				if src == entries[0].Source {
					allowed = true
					break
				}
			}
			if !allowed {
				log.Printf("[DEBUG] ОТКЛОНЕНО: источник '%s' не в белом списке", entries[0].Source)
				http.Error(w, "Источник не авторизован", http.StatusForbidden)
				return
			}
		}

		// Добавляем КАЖДЫЙ объект отдельно
		for i, entry := range entries {
			entryBody, err := json.Marshal(entry)
			if err != nil {
				log.Printf("[DEBUG] ОШИБКА маршала объекта %d: %v", i, err)
				continue
			}
			log.Printf("[DEBUG] Добавляю объект %d: %s", i, string(entryBody))
			if err := writeBuffer.Append(entryBody); err != nil {
				log.Printf("[DEBUG] ОШИБКА добавления объекта %d: %v", i, err)
				http.Error(w, "Ошибка записи", http.StatusInternalServerError)
				return
			}
		}
	} else {
		// Одиночный объект
		var entry LogEntry
		if err := json.Unmarshal(body, &entry); err != nil {
			log.Printf("[DEBUG] ОШИБКА: не удалось распарсить как объект: %v", err)
			http.Error(w, "Неверный формат JSON", http.StatusBadRequest)
			return
		}

		if config.AuthMode == "whitelist" {
			allowed := false
			for _, src := range config.AllowedSources {
				if src == entry.Source {
					allowed = true
					break
				}
			}
			if !allowed {
				log.Printf("[DEBUG] ОТКЛОНЕНО: источник '%s' не в белом списке", entry.Source)
				http.Error(w, "Источник не авторизован", http.StatusForbidden)
				return
			}
		}

		log.Printf("[DEBUG] Добавляю одиночный объект: %s", string(body))
		if err := writeBuffer.Append(body); err != nil {
			log.Printf("[DEBUG] ОШИБКА добавления: %v", err)
			http.Error(w, "Ошибка записи", http.StatusInternalServerError)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"ok"}`))
	log.Printf("[DEBUG] === ЛОГ УСПЕШНО ПРИНЯТ ===")
}

func handleFilter(w http.ResponseWriter, r *http.Request) {
	startTimeAll := time.Now()

	if r.Method != http.MethodPost {
		http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed)
		return
	}

	var req FilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("[ОШИБКА] Неверный формат запроса: %v, IP: %s", err, r.RemoteAddr)
		http.Error(w, "Неверный формат запроса", http.StatusBadRequest)
		return
	}

	startTime, err := time.Parse(time.RFC3339, req.StartTime)
	if err != nil {
		msg := fmt.Sprintf("Неверный формат start_time: %s. Ожидается формат RFC3339 (например, 2025-01-15T10:30:00Z)", req.StartTime)
		log.Printf("[ОШИБКА] %s, IP: %s", msg, r.RemoteAddr)
		http.Error(w, msg, http.StatusBadRequest)
		return
	}

	endTime, err := time.Parse(time.RFC3339, req.EndTime)
	if err != nil {
		msg := fmt.Sprintf("Неверный формат end_time: %s. Ожидается формат RFC3339 (например, 2025-01-15T10:30:00Z)", req.EndTime)
		log.Printf("[ОШИБКА] %s, IP: %s", msg, r.RemoteAddr)
		http.Error(w, msg, http.StatusBadRequest)
		return
	}

	if startTime.After(endTime) {
		msg := fmt.Sprintf("Начало периода (%s) не может быть позже окончания периода (%s)", req.StartTime, req.EndTime)
		log.Printf("[ОШИБКА] %s, IP: %s", msg, r.RemoteAddr)
		http.Error(w, msg, http.StatusBadRequest)
		return
	}

	levelMap := make(map[string]bool)
	for _, l := range req.Levels {
		levelMap[l] = true
	}

	entries, err := searchLogs(startTime, endTime, levelMap, req.SearchText)
	if err != nil {
		log.Printf("[ОШИБКА] Поиск логов: %v, IP: %s", err, r.RemoteAddr)
		http.Error(w, "Ошибка выполнения поиска", http.StatusInternalServerError)
		return
	}

	duration := time.Since(startTimeAll)

	// Сортировка по умолчанию - по времени (новые сверху)
	sort.Slice(entries, func(i, j int) bool {
		ti, _ := time.Parse(time.RFC3339, entries[i].Timestamp)
		tj, _ := time.Parse(time.RFC3339, entries[j].Timestamp)
		return ti.After(tj)
	})

	// Параметры пагинации и сортировки
	page := 1
	pageSize := 100
	sortBy := r.URL.Query().Get("sort_by")
	sortOrder := r.URL.Query().Get("sort_order")
	if sortOrder == "" {
		sortOrder = "desc"
	}

	if p := r.URL.Query().Get("page"); p != "" {
		fmt.Sscanf(p, "%d", &page)
	}
	if ps := r.URL.Query().Get("page_size"); ps != "" {
		fmt.Sscanf(ps, "%d", &pageSize)
	}
	if page < 1 {
		page = 1
	}

	// Сортировка по запросу пользователя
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

	// Обработка pageSize == -1 (показать все записи одной страницей)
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
			r.RemoteAddr,
			req.StartTime,
			req.EndTime,
			req.Levels,
			req.SearchText,
			total,
			sortBy,
			sortOrder,
			duration.Seconds(),
		)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(response)
		return
	}

	// Ограничения для pageSize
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
		r.RemoteAddr,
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

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(response)
}
func handleStatus(w http.ResponseWriter, r *http.Request) {
	meta := writeBuffer.GetMeta()
	status := map[string]interface{}{
		"current_file_size":     meta.CurrentSize,
		"current_records_count": meta.RecordsCount,
		"archive_dir":           config.ArchiveDir,
		"current_dir":           config.CurrentDir,
		"max_file_size_mb":      config.MaxFileSizeMB,
		"workers_count":         config.WorkersCount,
		"auth_mode":             config.AuthMode,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(status)
}

func handleListArchives(w http.ResponseWriter, r *http.Request) {
	indexPath := filepath.Join(config.ArchiveDir, "index.json")
	data, err := os.ReadFile(indexPath)
	if err != nil {
		http.Error(w, "Ошибка чтения индекса", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(data)
}

func handleExport(w http.ResponseWriter, r *http.Request) {
	startTimeAll := time.Now()

	if r.Method != http.MethodPost {
		http.Error(w, "Метод не поддерживается", http.StatusMethodNotAllowed)
		return
	}

	var req FilterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Неверный формат запроса", http.StatusBadRequest)
		return
	}

	startTime, err := time.Parse(time.RFC3339, req.StartTime)
	if err != nil {
		http.Error(w, "Неверный формат start_time", http.StatusBadRequest)
		return
	}

	endTime, err := time.Parse(time.RFC3339, req.EndTime)
	if err != nil {
		http.Error(w, "Неверный формат end_time", http.StatusBadRequest)
		return
	}

	if startTime.After(endTime) {
		http.Error(w, "start_time не может быть позже end_time", http.StatusBadRequest)
		return
	}

	levelMap := make(map[string]bool)
	for _, l := range req.Levels {
		levelMap[l] = true
	}

	entries, err := searchLogs(startTime, endTime, levelMap, req.SearchText)
	if err != nil {
		log.Printf("[ОШИБКА] Экспорт логов: %v, IP: %s", err, r.RemoteAddr)
		http.Error(w, "Ошибка экспорта", http.StatusInternalServerError)
		return
	}

	duration := time.Since(startTimeAll)

	// Логируем экспорт
	log.Printf("[ЭКСПОРТ] IP: %s, интервал: %s - %s, уровни: %v, текст: \"%s\", экспортировано: %d, время: %.3f сек",
		r.RemoteAddr,
		req.StartTime,
		req.EndTime,
		req.Levels,
		req.SearchText,
		len(entries),
		duration.Seconds(),
	)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=export.json")
	json.NewEncoder(w).Encode(entries)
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
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func handleDiskUsage(w http.ResponseWriter, r *http.Request) {
	var totalSize int64 = 0

	// Размер директории current
	currentSize := getDirSize(config.CurrentDir)
	// Размер директории archive
	archiveSize := getDirSize(config.ArchiveDir)
	totalSize = currentSize + archiveSize

	response := map[string]interface{}{
		"current_dir_size": currentSize,
		"archive_dir_size": archiveSize,
		"total_size":       totalSize,
		"total_size_mb":    float64(totalSize) / (1024 * 1024),
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(response)
}

func handleQueueSize(w http.ResponseWriter, r *http.Request) {
	queueSize := len(compressQueue)

	response := map[string]interface{}{
		"queue_size": queueSize,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(response)
}

func handleLastTimestamp(w http.ResponseWriter, r *http.Request) {
	meta := writeBuffer.GetMeta()
	lastTs := meta.LastTimestamp
	if lastTs == "" {
		lastTs = "Нет записей"
	} else {
		// Форматируем для читаемого отображения
		if t, err := time.Parse(time.RFC3339, lastTs); err == nil {
			lastTs = t.Format("2006-01-02 15:04:05")
		}
	}

	response := map[string]interface{}{
		"last_timestamp": lastTs,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(response)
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

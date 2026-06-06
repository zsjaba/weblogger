package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	BufferSize    = 64 * 1024
	FlushInterval = 5 * time.Second
)

type WriteBuffer struct {
	buf       []byte
	mu        sync.Mutex
	timer     *time.Timer
	config    *Config
	lastFlush time.Time
	meta      *CurrentMeta
}

type CurrentMeta struct {
	CurrentSize   int64  `json:"current_size_bytes"`
	LastTimestamp string `json:"last_timestamp"`
	RecordsCount  int64  `json:"records_count"`
}

func NewWriteBuffer(cfg *Config) *WriteBuffer {
	wb := &WriteBuffer{
		buf:    make([]byte, 0, BufferSize),
		config: cfg,
		meta:   &CurrentMeta{},
	}
	wb.loadMeta()

	// Создаём таймер
	wb.timer = time.NewTimer(FlushInterval)
	wb.timer.Stop()

	// Запускаем горутину для прослушивания таймера
	go func() {
		for range wb.timer.C {
			log.Printf("[BUFFER] Таймер сработал")
			wb.Flush()
		}
	}()

	return wb
}

func (wb *WriteBuffer) Append(data []byte) error {
	wb.mu.Lock()
	defer wb.mu.Unlock()

	log.Printf("[BUFFER] Append, размер данных: %d байт, текущий буфер: %d байт", len(data), len(wb.buf))

	wb.buf = append(wb.buf, data...)
	wb.buf = append(wb.buf, '\n')

	log.Printf("[BUFFER] После добавления: %d байт", len(wb.buf))

	// Перезапускаем таймер при каждом добавлении данных
	wb.resetTimerLocked()

	if len(wb.buf) >= BufferSize {
		log.Printf("[BUFFER] Достигнут порог размера, сбрасываю")
		return wb.flushLocked()
	}

	return nil
}

func (wb *WriteBuffer) resetTimerLocked() {
	// Останавливаем старый таймер
	if !wb.timer.Stop() {
		// Если таймер уже сработал, нужно вычитать из канала
		select {
		case <-wb.timer.C:
		default:
		}
	}
	// Запускаем заново
	wb.timer.Reset(FlushInterval)
	log.Printf("[BUFFER] Таймер перезапущен на %v", FlushInterval)
}

func (wb *WriteBuffer) Flush() error {
	wb.mu.Lock()
	defer wb.mu.Unlock()
	return wb.flushLocked()
}

func (wb *WriteBuffer) flushLocked() error {
	if len(wb.buf) == 0 {
		log.Printf("[BUFFER] Буфер пуст, сброс не требуется")
		return nil
	}
	// ПРОВЕРКА СВОБОДНОГО МЕСТА НА ДИСКЕ
	freeSpace, err := getFreeSpace(wb.config.CurrentDir)
	if err != nil {
		log.Printf("[BUFFER] НЕ УДАЛОСЬ ПРОВЕРИТЬ МЕСТО НА ДИСКЕ: %v", err)
	} else {
		// Минимально необходимое место: размер буфера + 10 МБ запаса
		requiredSpace := uint64(len(wb.buf)) + 10*1024*1024
		if freeSpace < requiredSpace {
			log.Printf("[BUFFER] ОШИБКА: НЕДОСТАТОЧНО МЕСТА НА ДИСКЕ (свободно: %d байт, требуется: %d байт)", freeSpace, requiredSpace)
			return fmt.Errorf("недостаточно дискового пространства: свободно %d байт", freeSpace)
		}
		log.Printf("[BUFFER] Свободное место на диске: %d байт", freeSpace)
	}

	log.Printf("[BUFFER] === НАЧАЛО СБРОСА, размер буфера: %d байт ===", len(wb.buf))

	currentPath := filepath.Join(wb.config.CurrentDir, "logs_current.json")

	f, err := os.OpenFile(currentPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		log.Printf("[BUFFER] ОШИБКА открытия файла: %v", err)
		return fmt.Errorf("не удалось открыть файл: %w", err)
	}
	defer f.Close()

	n, err := f.Write(wb.buf)
	if err != nil {
		log.Printf("[BUFFER] ОШИБКА записи: %v", err)
		return fmt.Errorf("ошибка записи в файл: %w", err)
	}
	log.Printf("[BUFFER] Записано %d байт в конец файла", n)

	if err := f.Sync(); err != nil {
		log.Printf("[BUFFER] Ошибка fsync: %v", err)
	}

	info, _ := os.Stat(currentPath)
	if info != nil {
		wb.meta.CurrentSize = info.Size()
		log.Printf("[BUFFER] Новый размер файла: %d байт", info.Size())
	}

	// Извлекаем временную метку последней записи из только что записанных данных
	lines := strings.Split(strings.TrimRight(string(wb.buf), "\n"), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		var entry LogEntry
		if err := json.Unmarshal([]byte(line), &entry); err == nil {
			wb.meta.LastTimestamp = entry.Timestamp
		}
	}

	// Обновляем количество записей
	recordCount := len(lines)
	wb.meta.RecordsCount += int64(recordCount)

	// Очищаем буфер
	wb.buf = wb.buf[:0]

	// Останавливаем таймер после сброса
	if !wb.timer.Stop() {
		select {
		case <-wb.timer.C:
		default:
		}
	}

	wb.saveMeta()

	log.Printf("[BUFFER] === СБРОС ЗАВЕРШЁН, last_timestamp: %s, records: %d ===", wb.meta.LastTimestamp, wb.meta.RecordsCount)
	return nil
}

func (wb *WriteBuffer) loadMeta() {
	metaPath := filepath.Join(wb.config.CurrentDir, "current_meta.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return
	}
	json.Unmarshal(data, wb.meta)
}

func (wb *WriteBuffer) saveMeta() {
	metaPath := filepath.Join(wb.config.CurrentDir, "current_meta.json")
	data, _ := json.MarshalIndent(wb.meta, "", "  ")
	os.WriteFile(metaPath, data, 0644)
}

func (wb *WriteBuffer) GetMeta() *CurrentMeta {
	wb.mu.Lock()
	defer wb.mu.Unlock()
	return wb.meta
}

// getFreeSpace возвращает свободное место в байтах для указанной директории
func getFreeSpace(path string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	// свободное место = свободные блоки * размер блока
	free := stat.Bavail * uint64(stat.Bsize)
	return free, nil
}

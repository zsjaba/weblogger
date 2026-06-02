package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

func checkAndRotate() {
	currentPath := filepath.Join(config.CurrentDir, "logs_current.json")

	info, err := os.Stat(currentPath)
	if err != nil {
		return
	}

	maxSize := int64(config.MaxFileSizeMB) * 1024 * 1024
	if info.Size() < maxSize {
		return
	}

	rotate()
}

func rotate() {
	currentPath := filepath.Join(config.CurrentDir, "logs_current.json")

	timestamp := time.Now().Format("20060102_150405")
	archiveName := fmt.Sprintf("logs_%s.json", timestamp)
	archivePath := filepath.Join(config.CurrentDir, archiveName)

	if err := os.Rename(currentPath, archivePath); err != nil {
		return
	}

	newFile, err := os.Create(currentPath)
	if err != nil {
		return
	}
	newFile.Close()

	compressQueue <- archivePath

	if writeBuffer != nil {
		writeBuffer.mu.Lock()
		writeBuffer.meta.CurrentSize = 0
		writeBuffer.meta.RecordsCount = 0
		writeBuffer.meta.LastTimestamp = ""
		writeBuffer.saveMeta()
		writeBuffer.mu.Unlock()
	}

	log.Printf("Выполнена ротация файла: %s", archiveName)
}

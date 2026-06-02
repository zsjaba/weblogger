package main

import (
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var (
	config        *Config
	writeBuffer   *WriteBuffer
	compressQueue chan string
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.Println("Запуск веб-сервиса сбора и анализа журналов событий")

	var err error
	config, err = LoadConfig("config.json")
	if err != nil {
		log.Fatalf("Ошибка загрузки конфигурации: %v", err)
	}

	compressQueue = make(chan string, 100)
	writeBuffer = NewWriteBuffer(config)

	go startCompressionWorkers()
	go startRotatorTicker()
	go handleSignals()

	http.HandleFunc("/", handleIndex)
	http.HandleFunc("/api/logs", handleLogs)
	http.HandleFunc("/api/filter", handleFilter)
	http.HandleFunc("/api/status", handleStatus)
	http.HandleFunc("/api/archives", handleListArchives)
	http.HandleFunc("/api/export", handleExport)
	http.HandleFunc("/api/disk-usage", handleDiskUsage)
	http.HandleFunc("/api/queue-size", handleQueueSize)
	http.HandleFunc("/api/last-timestamp", handleLastTimestamp)

	log.Printf("HTTP-сервер запущен на порту 8080")
	log.Printf("Директория активных логов: %s", config.CurrentDir)
	log.Printf("Директория архивов: %s", config.ArchiveDir)

	if err := http.ListenAndServe(":8080", nil); err != nil {
		log.Fatalf("Ошибка запуска сервера: %v", err)
	}
}

func handleSignals() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGTERM, syscall.SIGINT)

	<-sigChan
	log.Println("Получен сигнал завершения, остановка сервиса")

	if writeBuffer != nil {
		writeBuffer.Flush()
	}

	os.Exit(0)
}

func startRotatorTicker() {
	ticker := time.NewTicker(time.Duration(config.CheckIntervalSec) * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		checkAndRotate()
	}
}

func startCompressionWorkers() {
	for i := 0; i < config.WorkersCount; i++ {
		go compressWorker(i)
	}
}

package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/valyala/fasthttp"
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

	// Настройка маршрутов с fasthttp
	router := func(ctx *fasthttp.RequestCtx) {
		path := string(ctx.Path())
		switch {
		case path == "/" && ctx.IsGet():
			handleIndex(ctx)
		case path == "/api/logs" && ctx.IsPost():
			handleLogs(ctx)
		case path == "/api/filter" && ctx.IsPost():
			handleFilter(ctx)
		case path == "/api/status" && ctx.IsGet():
			handleStatus(ctx)
		case path == "/api/archives" && ctx.IsGet():
			handleListArchives(ctx)
		case path == "/api/export" && ctx.IsPost():
			handleExport(ctx)
		case path == "/api/disk-usage" && ctx.IsGet():
			handleDiskUsage(ctx)
		case path == "/api/queue-size" && ctx.IsGet():
			handleQueueSize(ctx)
		case path == "/api/last-timestamp" && ctx.IsGet():
			handleLastTimestamp(ctx)
		default:
			ctx.Error("Not Found", fasthttp.StatusNotFound)
		}
	}

	server := &fasthttp.Server{
		Handler: router,
		Name:    "weblogger",
	}

	log.Printf("HTTP-сервер запущен на порту 8080")
	log.Printf("Директория активных логов: %s", config.CurrentDir)
	log.Printf("Директория архивов: %s", config.ArchiveDir)

	if err := server.ListenAndServe(":8080"); err != nil {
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

package main

import (
    "log"
    "os"
    "os/signal"
    "syscall"
)

func init() {
    go func() {
        sigChan := make(chan os.Signal, 1)
        signal.Notify(sigChan, syscall.SIGHUP)

        for range sigChan {
            newConfig, err := LoadConfig("config.json")
            if err != nil {
                log.Printf("Ошибка перезагрузки конфигурации: %v", err)
                continue
            }
            config = newConfig
            log.Println("Конфигурация перезагружена")
        }
    }()
}

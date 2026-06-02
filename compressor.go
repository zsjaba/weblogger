package main

import (
    "compress/gzip"
    "io"
    "log"
    "os"
    "path/filepath"
    "time"
)

func compressWorker(workerID int) {
    for filePath := range compressQueue {
        log.Printf("Воркер %d: сжатие файла %s", workerID, filepath.Base(filePath))

        err := compressFile(filePath)
        if err != nil {
            log.Printf("Воркер %d: ошибка сжатия %s: %v", workerID, filepath.Base(filePath), err)

            go func() {
                time.Sleep(5 * time.Second)
                compressQueue <- filePath
            }()
            continue
        }

        log.Printf("Воркер %d: успешно сжат %s", workerID, filepath.Base(filePath))
    }
}

func compressFile(filePath string) error {
    src, err := os.Open(filePath)
    if err != nil {
        return err
    }
    defer src.Close()

    archiveName := filepath.Base(filePath) + ".gz"
    archivePath := filepath.Join(config.ArchiveDir, archiveName)

    dst, err := os.Create(archivePath)
    if err != nil {
        return err
    }
    defer dst.Close()

    gzWriter := gzip.NewWriter(dst)
    defer gzWriter.Close()

    _, err = io.Copy(gzWriter, src)
    if err != nil {
        return err
    }

    if err := gzWriter.Flush(); err != nil {
        return err
    }

    if err := src.Close(); err != nil {
        return err
    }

    if err := os.Remove(filePath); err != nil {
        return err
    }

    updateIndex(filepath.Base(archivePath), archivePath)

    return nil
}

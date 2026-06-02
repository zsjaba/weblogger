package main

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"

	"time"
)

type IndexEntry struct {
	Filename       string `json:"filename"`
	FirstTimestamp string `json:"first_ts"`
	LastTimestamp  string `json:"last_ts"`
	SizeBytes      int64  `json:"size_bytes"`
}

func updateIndex(filename, archivePath string) {
	firstTs, lastTs := extractTimestampsFromArchive(archivePath)

	info, _ := os.Stat(archivePath)
	size := int64(0)
	if info != nil {
		size = info.Size()
	}

	entry := IndexEntry{
		Filename:       filename,
		FirstTimestamp: firstTs,
		LastTimestamp:  lastTs,
		SizeBytes:      size,
	}

	indexPath := filepath.Join(config.ArchiveDir, "index.json")

	var entries []IndexEntry
	data, err := os.ReadFile(indexPath)
	if err == nil {
		json.Unmarshal(data, &entries)
	}

	found := false
	for i, e := range entries {
		if e.Filename == filename {
			entries[i] = entry
			found = true
			break
		}
	}
	if !found {
		entries = append(entries, entry)
	}

	newData, _ := json.MarshalIndent(entries, "", "  ")
	os.WriteFile(indexPath, newData, 0644)
}

func extractTimestampsFromArchive(archivePath string) (string, string) {
	file, err := os.Open(archivePath)
	if err != nil {
		return "", ""
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return "", ""
	}
	defer gzReader.Close()

	var firstTs, lastTs string
	decoder := json.NewDecoder(gzReader)

	for {
		var obj map[string]interface{}
		if err := decoder.Decode(&obj); err != nil {
			break
		}
		if ts, ok := obj["timestamp"].(string); ok {
			if firstTs == "" {
				firstTs = ts
			}
			lastTs = ts
		}
	}

	return firstTs, lastTs
}

func queryIndex(startTime, endTime time.Time) []string {
	indexPath := filepath.Join(config.ArchiveDir, "index.json")

	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil
	}

	var entries []IndexEntry
	json.Unmarshal(data, &entries)

	var result []string
	for _, entry := range entries {
		first, _ := time.Parse(time.RFC3339, entry.FirstTimestamp)
		last, _ := time.Parse(time.RFC3339, entry.LastTimestamp)

		if (first.Before(endTime) || first.Equal(endTime)) &&
			(last.After(startTime) || last.Equal(startTime)) {
			result = append(result, entry.Filename)
		}
	}

	return result
}

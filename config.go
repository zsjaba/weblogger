package main

import (
	"encoding/json"
	"fmt"
	"os"
)

type Config struct {
	MaxFileSizeMB    int      `json:"max_file_size_mb"`
	CheckIntervalSec int      `json:"check_interval_sec"`
	CurrentDir       string   `json:"current_dir"`
	ArchiveDir       string   `json:"archive_dir"`
	WorkersCount     int      `json:"workers_count"`
	AuthMode         string   `json:"auth_mode"`
	AllowedSources   []string `json:"allowed_sources"`
	JWTSecret        string   `json:"jwt_secret"`
	JWTExpiryHours   int      `json:"jwt_expiry_hours"`
}

func LoadConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть конфигурационный файл: %w", err)
	}
	defer file.Close()

	var config Config
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("ошибка парсинга конфигурации: %w", err)
	}

	if err := ValidateConfig(&config); err != nil {
		return nil, err
	}

	return &config, nil
}

func ValidateConfig(c *Config) error {
	if c.MaxFileSizeMB <= 0 {
		c.MaxFileSizeMB = 100
	}
	if c.CheckIntervalSec <= 0 {
		c.CheckIntervalSec = 30
	}
	if c.CurrentDir == "" {
		c.CurrentDir = "./logs/current"
	}
	if c.ArchiveDir == "" {
		c.ArchiveDir = "./logs/archive"
	}
	if c.WorkersCount <= 0 {
		c.WorkersCount = 3
	}
	if c.AuthMode == "" {
		c.AuthMode = "none"
	}
	if c.JWTExpiryHours <= 0 {
		c.JWTExpiryHours = 168
	}

	if err := os.MkdirAll(c.CurrentDir, 0755); err != nil {
		return fmt.Errorf("не удалось создать директорию current: %w", err)
	}
	if err := os.MkdirAll(c.ArchiveDir, 0755); err != nil {
		return fmt.Errorf("не удалось создать директорию archive: %w", err)
	}

	return nil
}

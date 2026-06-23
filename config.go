package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
)

type FieldType string

const (
	FieldTypeString  FieldType = "string"
	FieldTypeInteger FieldType = "integer"
	FieldTypeFloat   FieldType = "float"
	FieldTypeBoolean FieldType = "boolean"
)

type FieldConfig struct {
	Type          FieldType `json:"type"`
	Required      bool      `json:"required"`
	UnknownAction string    `json:"unknown_action"` // reject, keep, drop
}
type Config struct {
	MaxFileSizeMB         int                    `json:"max_file_size_mb"`
	CheckIntervalSec      int                    `json:"check_interval_sec"`
	CurrentDir            string                 `json:"current_dir"`
	ArchiveDir            string                 `json:"archive_dir"`
	WorkersCount          int                    `json:"workers_count"`
	AuthMode              string                 `json:"auth_mode"`
	AllowedSources        []string               `json:"allowed_sources"`
	FieldsConfig          map[string]FieldConfig `json:"fields_config"`          // Справочник полей
	DefaultUnknownAction  string                 `json:"default_unknown_action"` // reject, keep, drop
	UnknownPrefix         string                 `json:"unknown_prefix"`
	StrictFieldValidation bool                   `json:"strict_field_validation"` // Включить/выключить валидацию
}

// DefaultConfig возвращает конфигурацию со значениями по умолчанию
func DefaultConfig() *Config {
	return &Config{
		MaxFileSizeMB:         100,
		CheckIntervalSec:      30,
		CurrentDir:            "./logs/current",
		ArchiveDir:            "./logs/archive",
		WorkersCount:          3,
		AuthMode:              "whitelist",
		AllowedSources:        []string{"web-server-01", "db-server-02", "app-server-03"},
		StrictFieldValidation: false, // По умолчанию выключено для обратной совместимости
		DefaultUnknownAction:  "keep",
		UnknownPrefix:         "_unknown_",
		FieldsConfig: map[string]FieldConfig{
			// Примеры полей (раскомментировать при необходимости)
			"user_id": {
				Type:          FieldTypeInteger,
				Required:      false,
				UnknownAction: "reject",
			},
			"response_time_ms": {
				Type:     FieldTypeFloat,
				Required: false,
			},
			"is_error": {
				Type:     FieldTypeBoolean,
				Required: false,
			},
			"endpoint": {
				Type:     FieldTypeString,
				Required: true,
			},
		},
	}
}

// SaveConfig сохраняет конфигурацию в файл
func (c *Config) SaveConfig(path string) error {
	data, err := json.MarshalIndent(c, "", "    ")
	if err != nil {
		return fmt.Errorf("ошибка маршалинга конфигурации: %w", err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("ошибка записи конфигурационного файла: %w", err)
	}
	return nil
}

func LoadConfig(path string) (*Config, error) {
	// Проверяем, существует ли файл
	if _, err := os.Stat(path); os.IsNotExist(err) {
		// Файла нет — создаём конфигурацию по умолчанию
		log.Printf("[CONFIG] Файл конфигурации %s не найден, создаю со значениями по умолчанию", path)
		defaultConfig := DefaultConfig()
		if err := defaultConfig.SaveConfig(path); err != nil {
			return nil, fmt.Errorf("не удалось создать конфигурационный файл: %w", err)
		}
		log.Printf("[CONFIG] Создан файл конфигурации: %s", path)
		return defaultConfig, nil
	}

	// Файл существует — читаем
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть конфигурационный файл: %w", err)
	}
	defer file.Close()

	var config Config
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&config); err != nil {
		// Если файл повреждён, логируем ошибку и создаём новый
		log.Printf("[CONFIG] Ошибка парсинга конфигурации: %v, создаю новый файл со значениями по умолчанию", err)
		defaultConfig := DefaultConfig()
		if err := defaultConfig.SaveConfig(path); err != nil {
			return nil, fmt.Errorf("не удалось создать конфигурационный файл: %w", err)
		}
		return defaultConfig, nil
	}

	if err := ValidateConfig(&config); err != nil {
		return nil, err
	}

	log.Printf("[CONFIG] Конфигурация загружена из файла: %s", path)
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

	if err := os.MkdirAll(c.CurrentDir, 0755); err != nil {
		return fmt.Errorf("не удалось создать директорию current: %w", err)
	}
	if err := os.MkdirAll(c.ArchiveDir, 0755); err != nil {
		return fmt.Errorf("не удалось создать директорию archive: %w", err)
	}

	return nil
}


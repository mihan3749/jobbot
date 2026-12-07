package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type Config struct {
	NotificationInterval int     `json:"notification_interval_seconds"`
	NotificationScore    int     `json:"notification_threshold"`
	CandidateLimit       int     `json:"candidate_limit"`
	LLMTimeout           int     `json:"llm_timeout_seconds"`
	LLMMaxTokens         int     `json:"llm_max_tokens"`
	LLMTemperature       float64 `json:"llm_temperature"`
	LLMJSONMode          bool    `json:"llm_json_mode"`
	Mode                 string  `json:"-"`
}

func Load(path, mode string) (Config, error) {
	cfg := Config{
		NotificationInterval: 30, NotificationScore: 75, CandidateLimit: 30,
		LLMTimeout: 25, LLMMaxTokens: 2300, Mode: mode,
	}
	if cfg.Mode == "" {
		cfg.Mode = "live"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Mode != "live" && cfg.Mode != "demo" && cfg.Mode != "demo-offline" {
		return cfg, fmt.Errorf("JOBBOT_MODE must be live, demo or demo-offline")
	}
	if cfg.NotificationInterval < 1 || cfg.NotificationScore < 0 || cfg.NotificationScore > 100 ||
		cfg.CandidateLimit < 1 || cfg.CandidateLimit > 100 || cfg.LLMTimeout < 1 ||
		cfg.LLMMaxTokens < 1 || cfg.LLMTemperature < 0 || cfg.LLMTemperature > 2 {
		return cfg, fmt.Errorf("invalid matching or OpenRouter limits")
	}
	return cfg, nil
}

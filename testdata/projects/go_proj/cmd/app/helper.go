package main

import (
	"encoding/json"
	"os"
	"strings"
)

// COMMENT_MARKER_GO_PROJ_HELPER: Unexported same-package config loader
type runtimeConfig struct {
	Region string `json:"region"`
	Factor int    `json:"factor"`
}

func loadRuntimeConfig(cfgPath, bannerPath string) (runtimeConfig, string, error) {
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		return runtimeConfig{}, "", err
	}
	var cfg runtimeConfig
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		return runtimeConfig{}, "", err
	}
	bannerBytes, err := os.ReadFile(bannerPath)
	if err != nil {
		return runtimeConfig{}, "", err
	}
	return cfg, strings.TrimSpace(string(bannerBytes)), nil
}

func localMultiplier(baseFactor int) int {
	return baseFactor + 1
}

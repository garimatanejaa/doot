package config_test

import (
	"path/filepath"
	"testing"

	"doot/internal/config"
)

// topics.example.yaml is what a new owner copies first; it must load as it is.
func TestExampleTopicsFileLoads(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "topics.example.yaml"))
	if err != nil {
		t.Fatalf("topics.example.yaml does not load: %v", err)
	}
	if len(cfg.Topics) != 2 || cfg.Topics[0].Mode != config.ModeAuto || cfg.Topics[1].Mode != config.ModeAsk {
		t.Fatalf("topics = %+v", cfg.Topics)
	}
}

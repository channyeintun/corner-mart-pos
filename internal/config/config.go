// Package config reads runtime settings from the environment.
package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds everything the server needs to boot.
type Config struct {
	Addr            string        // listen address, e.g. ":8080"
	DatabasePath    string        // path to the SQLite file
	SessionTTL      time.Duration // how long a signed-in session lasts
	SecureCookies   bool          // set Secure on cookies (needs HTTPS)
	Dev             bool          // reload templates from disk on every request
	ShutdownTimeout time.Duration

	// Assistant is empty unless the shop has pointed the till at a local model.
	Assistant AssistantConfig
}

// Load builds a Config from the environment, applying sensible defaults for a
// single-store deployment on a shop counter machine.
func Load() Config {
	cfg := Config{
		Addr:            env("POS_ADDR", ":8080"),
		DatabasePath:    env("POS_DB", defaultDBPath()),
		SessionTTL:      envDuration("POS_SESSION_TTL", 14*24*time.Hour),
		SecureCookies:   envBool("POS_SECURE_COOKIES", false),
		Dev:             envBool("POS_DEV", false),
		ShutdownTimeout: envDuration("POS_SHUTDOWN_TIMEOUT", 10*time.Second),
		Assistant: AssistantConfig{
			// Points at an OpenAI-compatible server. The LiteRT-LM CLI's server
			// mode and Ollama both speak it, so either works unchanged.
			BaseURL: env("POS_ASSISTANT_URL", ""),
			Model:   env("POS_ASSISTANT_MODEL", "gemma-4-E2B-it"),
			APIKey:  env("POS_ASSISTANT_KEY", ""),

			ModelPath: env("POS_ASSISTANT_MODEL_PATH", ""),
			Backend:   env("POS_ASSISTANT_BACKEND", "cpu"),
		},
	}
	return cfg
}

// defaultDBPath puts the database next to the binary's working directory so a
// shop can copy one folder to back everything up.
func defaultDBPath() string {
	dir := "data"
	if wd, err := os.Getwd(); err == nil {
		dir = filepath.Join(wd, "data")
	}
	return filepath.Join(dir, "pos.db")
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

// AssistantConfig is how an operator points the till at a local model. All of
// it is optional; with no URL the assistant does not exist as far as the app is
// concerned.
type AssistantConfig struct {
	// BaseURL points at an OpenAI-compatible server (the LiteRT-LM CLI's
	// server mode, or Ollama). Pure Go, cross-compiles, second process.
	BaseURL string
	Model   string
	APIKey  string

	// ModelPath loads a .litertlm file into this process instead. It needs a
	// binary built with `-tags litertlm`, which means cgo and a local
	// LiteRT-LM build; in exchange there is nothing else to start.
	ModelPath string
	Backend   string // cpu or gpu
}

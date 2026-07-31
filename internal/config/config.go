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

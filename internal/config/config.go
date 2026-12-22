package config

import (
	"errors"
	"os"
	"strconv"
	"time"
)

type Config struct {
	HTTPAddr        string
	DatabaseURL     string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	QueryTimeout    time.Duration
}

func Load() (Config, error) {
	var cfg Config
	var err error

	cfg.HTTPAddr = os.Getenv("HTTP_ADDR")
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = ":8080"
	}

	cfg.DatabaseURL = os.Getenv("DATABASE_URL")
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	cfg.MaxOpenConns, err = strconv.Atoi(os.Getenv("DB_MAX_OPEN_CONNS"))
	if err != nil || cfg.MaxOpenConns <= 0 {
		return Config{}, errors.New("DB_MAX_OPEN_CONNS must be a positive integer")
	}

	cfg.MaxIdleConns, err = strconv.Atoi(os.Getenv("DB_MAX_IDLE_CONNS"))
	if err != nil || cfg.MaxIdleConns < 0 || cfg.MaxIdleConns > cfg.MaxOpenConns {
		return Config{}, errors.New("DB_MAX_IDLE_CONNS must be between 0 and DB_MAX_OPEN_CONNS")
	}

	cfg.ConnMaxLifetime, err = time.ParseDuration(os.Getenv("DB_CONN_MAX_LIFETIME"))
	if err != nil || cfg.ConnMaxLifetime <= 0 {
		return Config{}, errors.New("DB_CONN_MAX_LIFETIME must be a positive duration")
	}

	cfg.QueryTimeout, err = time.ParseDuration(os.Getenv("DB_QUERY_TIMEOUT"))
	if err != nil || cfg.QueryTimeout <= 0 {
		return Config{}, errors.New("DB_QUERY_TIMEOUT must be a positive duration")
	}

	return cfg, nil
}

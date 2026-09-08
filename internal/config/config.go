package config

import (
	"fmt"
	"os"
)

type Config struct {
	Host string
	Port string
)

func Load() Config {
	return Config{
		Host:	envOrDefault("CYPRESS_HOST", "127.0.0.1"),
		Port:	envOrDefault("CYPRESS_PORT", "8080"),
	}
}

func (c Config) Address() string {
	return fmt.Sprintf("%s:%s", c.Host, c.Port)
}

func envOrDefault(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}

	return value
}

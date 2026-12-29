// Package config reads configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
)

func getEnv(key string, defaultValue string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return defaultValue
}

// GetConnectionStringPostgres returns the PostgreSQL connection string.
func GetConnectionStringPostgres() string {
	connectString := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable binary_parameters=yes",
		getEnv("DB_HOST", "postgres"),
		getEnv("DB_PORT", "5432"),
		getEnv("DB_USER", "postgres"),
		getEnv("DB_PASSWORD", "12345678"),
		getEnv("DB_NAME", "urls_and_codes"),
	)

	return connectString
}

// GetConnectionStringRedis returns the Redis connection string.
func GetConnectionStringRedis() string {
	redisHost := getEnv("REDIS_HOST", "redis")
	if redisHost == "" {
		redisHost = "localhost"
	}

	redisPort := getEnv("REDIS_PORT", "6379")
	if redisPort == "" {
		redisPort = "6379"
	}

	addr := fmt.Sprintf("%s:%s", redisHost, redisPort)

	return addr
}

func RateLimit() (int, error) {
	limit, err := strconv.Atoi(getEnv("RATE_LIMIT_PER_MINUTE", "60"))
	if err != nil || limit < 0 {
		return 0, fmt.Errorf("RATE_LIMIT_PER_MINUTE must be a non-negative integer")
	}
	return limit, nil
}

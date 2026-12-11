package config

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config holds all application configuration values.
type Config struct {
	// Server
	AppPort string
	AppEnv  string

	// Database
	DatabaseURL       string
	DBMaxOpenConns    int
	DBMaxIdleConns    int
	DBConnMaxLifetime time.Duration

	// Redis
	RedisAddr     string
	RedisPassword string
	RedisDB       int

	// JWT
	JWTSecret     string
	JWTAccessTTL  time.Duration
	JWTRefreshTTL time.Duration

	// Rate Limit
	RateLimitRPS   int
	RateLimitBurst int

	// Cloudinary
	CloudinaryURL string

	// CORS
	CORSAllowedOrigins []string

	// Webhook
	WebhookSecret string

	// PayOS
	PayOSClientID    string
	PayOSApiKey      string
	PayOSChecksumKey string

	// Google Cloud Vision API
	GoogleCloudCredentialsPath string

	// Gemini AI / CCCD OCR Service
	GeminiAPIKey           string
	GeminiModel            string
	GeminiTimeoutSec       float64
	GeminiQuotaCooldownSec float64
	GeminiFallbackModels   []string
	CCCDVisionFallback     bool
	CCCDMaxConcurrency     int
	WSDisconnectGrace      time.Duration
}

// Load reads configuration from the .env file and environment variables.
// Environment variables take precedence over .env file values.
func Load() (*Config, error) {
	// Attempt to load .env file; not fatal if missing in production.
	if err := godotenv.Load(); err != nil {
		log.Println("[config] .env file not found, relying on environment variables")
	}

	cfg := &Config{
		AppPort:                    getEnv("APP_PORT", "8080"),
		AppEnv:                     getEnv("APP_ENV", "production"),
		DatabaseURL:                mustGetEnv("DATABASE_URL"),
		JWTSecret:                  mustGetEnv("JWT_SECRET"),
		CloudinaryURL:              mustGetEnv("CLOUDINARY_URL"),
		WebhookSecret:              getEnv("WEBHOOK_SECRET", ""),
		PayOSClientID:              getEnv("PAY_OS_CLIENT_ID", ""),
		PayOSApiKey:                getEnv("PAY_OS_API_KEY", ""),
		PayOSChecksumKey:           getEnv("PAY_OS_CHECKSUM_KEY", ""),
		CORSAllowedOrigins:         strings.Split(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:5173"), ","),
		GoogleCloudCredentialsPath: getEnv("GOOGLE_CLOUD_CREDENTIALS_PATH", ""),
		GeminiAPIKey:               getEnv("GEMINI_API_KEY", ""),
		GeminiModel:                getEnv("GEMINI_MODEL", "gemini-3-flash-preview"),
		RedisAddr:                  getEnv("REDIS_ADDR", "localhost:6379"),
		RedisPassword:              getEnv("REDIS_PASSWORD", ""),
	}

	var err error

	cfg.GeminiTimeoutSec, _ = strconv.ParseFloat(getEnv("GEMINI_TIMEOUT_S", "45"), 64)
	if cfg.GeminiTimeoutSec <= 0 {
		cfg.GeminiTimeoutSec = 45.0
	}
	cfg.GeminiQuotaCooldownSec, _ = strconv.ParseFloat(getEnv("GEMINI_QUOTA_COOLDOWN_S", "60"), 64)
	if cfg.GeminiQuotaCooldownSec <= 0 {
		cfg.GeminiQuotaCooldownSec = 60.0
	}
	cfg.CCCDVisionFallback = getEnv("CCCD_VISION_FALLBACK", "true") != "false"
	if raw := strings.TrimSpace(getEnv("GEMINI_FALLBACK_MODELS", "")); raw != "" {
		for _, m := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(m); trimmed != "" {
				cfg.GeminiFallbackModels = append(cfg.GeminiFallbackModels, trimmed)
			}
		}
	}
	cfg.CCCDMaxConcurrency, _ = strconv.Atoi(getEnv("CCCD_MAX_CONCURRENCY", "4"))
	if cfg.CCCDMaxConcurrency <= 0 {
		cfg.CCCDMaxConcurrency = 4
	}

	wsGraceMS, err := strconv.Atoi(getEnv("WS_DISCONNECT_GRACE_MS", "3000"))
	if err != nil || wsGraceMS < 0 {
		return nil, fmt.Errorf("invalid WS_DISCONNECT_GRACE_MS: %v", err)
	}
	cfg.WSDisconnectGrace = time.Duration(wsGraceMS) * time.Millisecond

	cfg.RedisDB, _ = strconv.Atoi(getEnv("REDIS_DB", "0"))

	cfg.DBMaxOpenConns, err = strconv.Atoi(getEnv("DB_MAX_OPEN_CONNS", "50"))
	if err != nil {
		return nil, fmt.Errorf("invalid DB_MAX_OPEN_CONNS: %w", err)
	}

	cfg.DBMaxIdleConns, err = strconv.Atoi(getEnv("DB_MAX_IDLE_CONNS", "15"))
	if err != nil {
		return nil, fmt.Errorf("invalid DB_MAX_IDLE_CONNS: %w", err)
	}

	cfg.DBConnMaxLifetime, err = time.ParseDuration(getEnv("DB_CONN_MAX_LIFETIME", "5m"))
	if err != nil {
		return nil, fmt.Errorf("invalid DB_CONN_MAX_LIFETIME: %w", err)
	}

	cfg.JWTAccessTTL, err = time.ParseDuration(getEnv("JWT_ACCESS_TTL", "24h"))
	if err != nil {
		return nil, fmt.Errorf("invalid JWT_ACCESS_TTL: %w", err)
	}

	cfg.JWTRefreshTTL, err = time.ParseDuration(getEnv("JWT_REFRESH_TTL", "168h"))
	if err != nil {
		return nil, fmt.Errorf("invalid JWT_REFRESH_TTL: %w", err)
	}

	cfg.RateLimitRPS, err = strconv.Atoi(getEnv("RATE_LIMIT_RPS", "10"))
	if err != nil {
		return nil, fmt.Errorf("invalid RATE_LIMIT_RPS: %w", err)
	}

	cfg.RateLimitBurst, err = strconv.Atoi(getEnv("RATE_LIMIT_BURST", "20"))
	if err != nil {
		return nil, fmt.Errorf("invalid RATE_LIMIT_BURST: %w", err)
	}

	return cfg, nil
}

// getEnv returns the value of the env variable or the fallback default.
func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

// mustGetEnv panics if the required env variable is not set.
func mustGetEnv(key string) string {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		log.Fatalf("[config] required environment variable %q is not set", key)
	}
	return v
}

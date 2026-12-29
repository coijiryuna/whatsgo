package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config menyimpan seluruh konfigurasi runtime aplikasi.
type Config struct {
	AppEnv            string
	Port              string
	APIKey            string
	DatabaseURL       string
	WebhookURL        string
	WebhookTimeout    time.Duration
	WALogLevel        string
	MaxMediaSizeBytes int64
	QRTimeout         time.Duration
	AdminUsername     string
	AdminPassword     string
	DashboardSecret   string
	CookieSecure      bool
	SessionTTL        time.Duration
	DevicePlatform    string
	DeviceOS          string
	DeviceVersion     string
	MinDelayMs        int
	MaxDelayMs        int
	TypingDurationMs  int
	QueueBufferSize   int
}

// Load memuat variabel environment dari file .env (jika tersedia) dan memvalidasi nilai wajib.
func Load() (*Config, error) {
	// Tidak mengembalikan error jika .env tidak ada agar tetap kompatibel dengan env systemd / container.
	_ = godotenv.Load()

	port := getEnvDefault("PORT", "8080")
	apiKey := strings.TrimSpace(os.Getenv("API_KEY"))
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))

	if apiKey == "" {
		return nil, fmt.Errorf("variabel environment API_KEY wajib diisi")
	}
	if dbURL == "" {
		return nil, fmt.Errorf("variabel environment DATABASE_URL wajib diisi")
	}

	webhookTimeoutSec := getEnvIntDefault("WEBHOOK_TIMEOUT_SECONDS", 10)
	maxMediaMB := getEnvIntDefault("MAX_MEDIA_SIZE_MB", 25)
	qrTimeoutSec := getEnvIntDefault("QR_TIMEOUT_SECONDS", 15)
	minDelayMs := getEnvIntDefault("MIN_DELAY_MS", 2000)
	maxDelayMs := getEnvIntDefault("MAX_DELAY_MS", 5000)
	typingDurMs := getEnvIntDefault("TYPING_DURATION_MS", 1500)
	queueBuf := getEnvIntDefault("QUEUE_BUFFER_SIZE", 500)

	if maxMediaMB <= 0 {
		maxMediaMB = 25
	}
	if qrTimeoutSec <= 0 {
		qrTimeoutSec = 15
	}
	if webhookTimeoutSec <= 0 {
		webhookTimeoutSec = 10
	}

	adminUser := strings.TrimSpace(os.Getenv("ADMIN_USERNAME"))
	adminPass := os.Getenv("ADMIN_PASSWORD")
	dashboardSecret := strings.TrimSpace(os.Getenv("DASHBOARD_SECRET"))
	cookieSecure := strings.EqualFold(getEnvDefault("COOKIE_SECURE", ""), "true")

	waLogLevel := strings.ToUpper(getEnvDefault("WA_LOG_LEVEL", "INFO"))
	switch waLogLevel {
	case "DEBUG", "INFO", "WARN", "ERROR":
	default:
		waLogLevel = "INFO"
	}

	appEnv := getEnvDefault("APP_ENV", "production")
	if !cookieSecure && strings.EqualFold(appEnv, "production") {
		cookieSecure = true
	}

	return &Config{
		AppEnv:            appEnv,
		Port:              port,
		APIKey:            apiKey,
		DatabaseURL:       dbURL,
		WebhookURL:        strings.TrimSpace(os.Getenv("WEBHOOK_URL")),
		WebhookTimeout:    time.Duration(webhookTimeoutSec) * time.Second,
		WALogLevel:        waLogLevel,
		MaxMediaSizeBytes: int64(maxMediaMB) * 1024 * 1024,
		QRTimeout:         time.Duration(qrTimeoutSec) * time.Second,
		AdminUsername:     adminUser,
		AdminPassword:     adminPass,
		DashboardSecret:   dashboardSecret,
		CookieSecure:      cookieSecure,
		SessionTTL:        8 * time.Hour,
		DevicePlatform:    getEnvDefault("DEVICE_PLATFORM", "CHROME"),
		DeviceOS:          getEnvDefault("DEVICE_OS", "Windows"),
		DeviceVersion:     getEnvDefault("DEVICE_VERSION", "10.0.0"),
		MinDelayMs:        minDelayMs,
		MaxDelayMs:        maxDelayMs,
		TypingDurationMs:  typingDurMs,
		QueueBufferSize:   queueBuf,
	}, nil
}

func getEnvDefault(key, fallback string) string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	return val
}

func getEnvIntDefault(key string, fallback int) int {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return fallback
	}
	return parsed
}

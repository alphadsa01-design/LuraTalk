package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Port                string
	DatabaseURL         string
	JWTSecret           string
	LiveKitHost         string
	LiveKitInternalHost string
	LiveKitAPIKey       string
	LiveKitAPISecret    string
	CORSAllowedOrigins  string
	Environment         string
	AdminAPIKey         string
	UploadMaxBytes      int64
	RateLimitPerMin     int
	TrustedProxyCIDRs   string
}

// loadEnvFile reads an opt-in local environment file if present and sets environment variables
func loadEnvFile(paths ...string) {
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		defer file.Close()

		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				k := strings.TrimSpace(parts[0])
				v := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
				if os.Getenv(k) == "" {
					os.Setenv(k, v)
				}
			}
		}
		break
	}
}

func LoadConfig() (*Config, error) {
	// Keep legacy deployment credentials out of the default local run.
	loadEnvFile(".env.local", "../../.env.local", "../.env.local")

	port := getEnv("PORT", "8080")
	dbURL := getEnv("DATABASE_URL", "auravoice.db") // SQLite embedded default
	env := getEnv("ENV", "development")

	jwtSecret := os.Getenv("JWT_SECRET")
	adminKey := os.Getenv("ADMIN_API_KEY")
	lkHost := os.Getenv("LIVEKIT_HOST")
	lkAPIKey := os.Getenv("LIVEKIT_API_KEY")
	lkAPISecret := os.Getenv("LIVEKIT_API_SECRET")
	corsOrigins := getEnv("CORS_ORIGINS", "http://localhost:3000,http://127.0.0.1:3000")
	maxUpload := int64(getEnvAsInt("UPLOAD_MAX_BYTES", 2097152))
	rateLimit := getEnvAsInt("RATE_LIMIT_PER_MIN", 120)
	production := strings.EqualFold(env, "production")
	if jwtSecret == "" && !production {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return nil, fmt.Errorf("generate development session key: %w", err)
		}
		jwtSecret = hex.EncodeToString(secret[:])
	}
	if len(jwtSecret) < 32 || strings.HasPrefix(jwtSecret, "aura_voice_super_secure") {
		return nil, fmt.Errorf("JWT_SECRET must contain at least 32 bytes and cannot use the old default")
	}
	if production && (len(adminKey) < 32 || strings.HasPrefix(adminKey, "aura_admin_master")) {
		return nil, fmt.Errorf("production requires a unique ADMIN_API_KEY of at least 32 bytes")
	}
	if lkHost != "" {
		endpoint, err := url.Parse(lkHost)
		if err != nil || endpoint.Host == "" || (endpoint.Scheme != "ws" && endpoint.Scheme != "wss") {
			return nil, fmt.Errorf("LIVEKIT_HOST must be a ws:// or wss:// URL")
		}
		if lkAPIKey == "" || len(lkAPISecret) < 32 || strings.HasPrefix(lkAPISecret, "secret_livekit_key_aura") {
			return nil, fmt.Errorf("LiveKit requires a configured API key and a unique secret of at least 32 bytes")
		}
	}

	return &Config{
		Port:                port,
		DatabaseURL:         dbURL,
		JWTSecret:           jwtSecret,
		LiveKitHost:         lkHost,
		LiveKitInternalHost: getEnv("LIVEKIT_INTERNAL_HOST", lkHost),
		LiveKitAPIKey:       lkAPIKey,
		LiveKitAPISecret:    lkAPISecret,
		CORSAllowedOrigins:  corsOrigins,
		Environment:         env,
		AdminAPIKey:         adminKey,
		UploadMaxBytes:      maxUpload,
		RateLimitPerMin:     max(1, rateLimit),
		TrustedProxyCIDRs:   os.Getenv("TRUSTED_PROXY_CIDRS"),
	}, nil
}

func (c *Config) GetParsedAllowedOrigins() []string {
	if c.CORSAllowedOrigins == "" {
		return []string{"http://localhost:3000", "http://127.0.0.1:3000"}
	}
	parts := strings.Split(c.CORSAllowedOrigins, ",")
	origins := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			origins = append(origins, trimmed)
		}
	}
	return origins
}

func (c *Config) IsOriginAllowed(origin string) bool {
	if origin == "" {
		return true // Allow non-browser clients / tools
	}
	for _, allowed := range c.GetParsedAllowedOrigins() {
		if strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func getEnvAsInt(key string, fallback int) int {
	if val := os.Getenv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	}
	return fallback
}

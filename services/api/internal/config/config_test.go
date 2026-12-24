package config

import (
	"strings"
	"testing"
)

func TestProductionRequiresCredentialsAndExactOrigins(t *testing.T) {
	t.Setenv("ENV", "production")
	t.Setenv("JWT_SECRET", "short")
	t.Setenv("ADMIN_API_KEY", strings.Repeat("a", 32))
	t.Setenv("LIVEKIT_HOST", "")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("production accepted a short session key")
	}

	t.Setenv("JWT_SECRET", strings.Repeat("j", 32))
	t.Setenv("ADMIN_API_KEY", "")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("production accepted an empty admin key")
	}
	t.Setenv("ADMIN_API_KEY", strings.Repeat("a", 32))
	t.Setenv("LIVEKIT_HOST", "wss://rtc.example.test")
	t.Setenv("LIVEKIT_API_KEY", "test-key")
	t.Setenv("LIVEKIT_API_SECRET", "")
	if _, err := LoadConfig(); err == nil {
		t.Fatal("enabled media accepted an empty key")
	}

	t.Setenv("LIVEKIT_API_SECRET", strings.Repeat("l", 32))
	t.Setenv("CORS_ORIGINS", "https://chat.example.test")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.IsOriginAllowed("https://chat.example.test") || cfg.IsOriginAllowed("https://chat.example.test.other.test") {
		t.Fatal("origins must match the configured values")
	}
}

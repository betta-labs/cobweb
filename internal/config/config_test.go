package config

import (
	"os"
	"strings"
	"testing"
)

func TestDefaultConfigValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected default config to be valid, got: %v", err)
	}
}

func TestEnvOverride(t *testing.T) {
	os.Setenv("COBWEB_GATEWAY_ADDR", ":9090")
	os.Setenv("COBWEB_LOG_LEVEL", "debug")
	defer func() {
		os.Unsetenv("COBWEB_GATEWAY_ADDR")
		os.Unsetenv("COBWEB_LOG_LEVEL")
	}()

	cfg, err := Load()
	if err != nil {
		t.Fatalf("failed to load config with env override: %v", err)
	}

	if cfg.Server.GatewayAddr != ":9090" {
		t.Errorf("expected GatewayAddr :9090, got %s", cfg.Server.GatewayAddr)
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("expected Log.Level debug, got %s", cfg.Log.Level)
	}
}

// TestEnvRenameCompat locks in the BettaGate -> Cobweb rename contract:
// COBWEB_* wins when both spellings are set, and the legacy BG_* name is still
// honoured when it is the only one present, so existing deployments keep
// booting across the rename.
func TestEnvRenameCompat(t *testing.T) {
	t.Run("legacy BG_ name still resolves", func(t *testing.T) {
		t.Setenv("BG_GATEWAY_ADDR", ":9191")
		t.Setenv("COBWEB_GATEWAY_ADDR", "")
		t.Setenv("COBWEB_ENV", "")
		t.Setenv("COBWEB_GATEWAY_ADDR", "")
		t.Setenv("GATEWAY_PORT", "")

		if got := getEnv("COBWEB_GATEWAY_ADDR", "BG_GATEWAY_ADDR", "COBWEB_GATEWAY_ADDR", "GATEWAY_PORT"); got != ":9191" {
			t.Errorf("expected legacy BG_ value to resolve, got %q", got)
		}
	})

	t.Run("COBWEB_ name wins over legacy", func(t *testing.T) {
		t.Setenv("BG_GATEWAY_ADDR", ":9191")
		t.Setenv("COBWEB_GATEWAY_ADDR", ":9292")

		if got := getEnv("COBWEB_GATEWAY_ADDR", "BG_GATEWAY_ADDR"); got != ":9292" {
			t.Errorf("expected COBWEB_ name to win, got %q", got)
		}
	})

	t.Run("unset resolves empty", func(t *testing.T) {
		t.Setenv("BG_GATEWAY_ADDR", "")
		t.Setenv("COBWEB_GATEWAY_ADDR", "")

		if got := GetEnv("COBWEB_GATEWAY_ADDR", "BG_GATEWAY_ADDR"); got != "" {
			t.Errorf("expected empty value when unset, got %q", got)
		}
	})
}

func TestValidationFailFast(t *testing.T) {
	tests := []struct {
		name      string
		modifyFn  func(c *Config)
		expectErr bool
	}{
		{
			name: "Invalid App Env",
			modifyFn: func(c *Config) {
				c.App.Env = "invalid_env"
			},
			expectErr: true,
		},
		{
			name: "Invalid Port High",
			modifyFn: func(c *Config) {
				c.Server.GatewayAddr = ":999999"
			},
			expectErr: true,
		},
		{
			name: "Empty DB URL",
			modifyFn: func(c *Config) {
				c.Database.URL = ""
			},
			expectErr: true,
		},
		{
			name: "Invalid Log Level",
			modifyFn: func(c *Config) {
				c.Log.Level = "invalid_log_level"
			},
			expectErr: true,
		},
		{
			name: "Short MasterSecret in Production",
			modifyFn: func(c *Config) {
				c.App.Env = "production"
				c.Security.MasterSecret = "short"
			},
			expectErr: true,
		},
		{
			name: "Valid MasterSecret in Production",
			modifyFn: func(c *Config) {
				c.App.Env = "production"
				c.Security.MasterSecret = "production-master-secret-32-bytes!!"
			},
			expectErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tt.modifyFn(cfg)
			err := cfg.Validate()
			if (err != nil) != tt.expectErr {
				t.Errorf("Validate() error = %v, expectErr %v", err, tt.expectErr)
			}
		})
	}
}

func TestRedactedSummary(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Database.URL = "postgres://user:super_secret_password@localhost:5432/cobweb?sslmode=disable"
	cfg.Security.MasterSecret = "my-super-secret-key-32b-length!"

	summary := cfg.RedactedSummary()

	if strings.Contains(summary, "super_secret_password") {
		t.Fatalf("RedactedSummary leaked database password: %s", summary)
	}

	if strings.Contains(summary, "my-super-secret-key-32b-length!") {
		t.Fatalf("RedactedSummary leaked security master secret: %s", summary)
	}

	if !strings.Contains(summary, "***REDACTED***") {
		t.Errorf("expected summary to contain ***REDACTED*** for DB URL password")
	}
}

func TestMaskURLSecret(t *testing.T) {
	raw := "postgres://admin:p%40ssword123@db.example.com:5432/mydb"
	masked := MaskURLSecret(raw)
	if strings.Contains(masked, "p%40ssword123") {
		t.Fatalf("MaskURLSecret failed to redact password from URL: %s", masked)
	}
	if !strings.Contains(masked, "***REDACTED***") {
		t.Fatalf("MaskURLSecret did not insert ***REDACTED***: %s", masked)
	}
}

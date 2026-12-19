package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfig_MissingFile(t *testing.T) {
	// Override home to a temp dir
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig returned error for missing file: %v", err)
	}
	if cfg.Token != "" || cfg.APIURL != "" || cfg.AgentID != "" {
		t.Fatalf("expected zero config, got %+v", cfg)
	}
}

func TestSaveAndLoadConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	original := &Config{
		Token:              "test-token-123",
		APIURL:             "https://app.qualitymax.io",
		AgentID:            "agent-uuid",
		APIKey:             "hex-api-key",
		RegistrationSecret: "secret",
	}

	if err := original.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Verify file permissions
	path := filepath.Join(tmp, ".qmax", "config.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("config file not created: %v", err)
	}
	perm := info.Mode().Perm()
	if perm != 0600 {
		t.Errorf("expected 0600 permissions, got %o", perm)
	}

	// Verify directory permissions
	dirInfo, err := os.Stat(filepath.Join(tmp, ".qmax"))
	if err != nil {
		t.Fatalf("config dir not created: %v", err)
	}
	dirPerm := dirInfo.Mode().Perm()
	if dirPerm != 0700 {
		t.Errorf("expected 0700 dir permissions, got %o", dirPerm)
	}

	// Load and compare
	loaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if loaded.Token != original.Token {
		t.Errorf("Token: got %q, want %q", loaded.Token, original.Token)
	}
	if loaded.APIURL != original.APIURL {
		t.Errorf("APIURL: got %q, want %q", loaded.APIURL, original.APIURL)
	}
	if loaded.AgentID != original.AgentID {
		t.Errorf("AgentID: got %q, want %q", loaded.AgentID, original.AgentID)
	}
	if loaded.APIKey != original.APIKey {
		t.Errorf("APIKey: got %q, want %q", loaded.APIKey, original.APIKey)
	}
	if loaded.RegistrationSecret != original.RegistrationSecret {
		t.Errorf("RegistrationSecret: got %q, want %q", loaded.RegistrationSecret, original.RegistrationSecret)
	}
}

func TestSaveConfig_JSONFormat(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	cfg := &Config{
		Token:  "tok",
		APIURL: "https://example.com",
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	path := filepath.Join(tmp, ".qmax", "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if raw["token"] != "tok" {
		t.Errorf("expected token=tok, got %v", raw["token"])
	}
}

func TestGetAPIBaseURL(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"https://app.qualitymax.io", "https://app.qualitymax.io"},
		{"https://app.qualitymax.io/", "https://app.qualitymax.io"},
		{"https://app.qualitymax.io/app", "https://app.qualitymax.io"},
		{"https://app.qualitymax.io/app/", "https://app.qualitymax.io"},
		{"", ""},
	}

	for _, tt := range tests {
		cfg := &Config{APIURL: tt.input}
		got := cfg.GetAPIBaseURL()
		if got != tt.want {
			t.Errorf("GetAPIBaseURL(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestLoadConfig_InvalidJSON(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	dir := filepath.Join(tmp, ".qmax")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, "config.json"), []byte("not json"), 0600)

	_, err := LoadConfig()
	if err == nil {
		t.Fatal("expected error for invalid JSON, got nil")
	}
}

func TestLoadAuthConfig_EnvironmentTokenTakesPrecedenceWithoutPersistence(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("QMAX_TOKEN", "")

	saved := &Config{Token: "saved-auth-placeholder", APIURL: "https://staging.example.test"}
	if err := saved.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	t.Setenv("QMAX_TOKEN", "environment-auth-placeholder")
	runtimeConfig, err := LoadAuthConfig()
	if err != nil {
		t.Fatalf("LoadAuthConfig failed: %v", err)
	}
	if runtimeConfig.Token != "environment-auth-placeholder" {
		t.Fatal("expected environment authentication to take precedence")
	}
	if runtimeConfig.APIURL != saved.APIURL {
		t.Fatalf("APIURL: got %q, want %q", runtimeConfig.APIURL, saved.APIURL)
	}

	if err := runtimeConfig.Save(); err != nil {
		t.Fatalf("Save of runtime config failed: %v", err)
	}
	t.Setenv("QMAX_TOKEN", "")
	persisted, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if persisted.Token != saved.Token {
		t.Fatal("environment authentication must not be persisted")
	}
}

func TestLoadAuthConfig_FallsBackToSavedToken(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("QMAX_TOKEN", "")

	saved := &Config{Token: "saved-auth-placeholder"}
	if err := saved.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	runtimeConfig, err := LoadAuthConfig()
	if err != nil {
		t.Fatalf("LoadAuthConfig failed: %v", err)
	}
	if runtimeConfig.Token != saved.Token {
		t.Fatal("expected saved authentication fallback")
	}
	if runtimeConfig.APIURL != defaultAPIURL {
		t.Fatalf("APIURL: got %q, want production default", runtimeConfig.APIURL)
	}
}

func TestLoadAuthConfig_EnvironmentTokenSurvivesInvalidSavedConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("QMAX_TOKEN", "environment-auth-placeholder")

	dir, err := ConfigDir()
	if err != nil {
		t.Fatalf("ConfigDir failed: %v", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	path, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath failed: %v", err)
	}
	if err := os.WriteFile(path, []byte("not-json"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	runtimeConfig, err := LoadAuthConfig()
	if err != nil {
		t.Fatalf("LoadAuthConfig failed: %v", err)
	}
	if runtimeConfig.Token != "environment-auth-placeholder" {
		t.Fatal("expected environment authentication despite invalid saved config")
	}
	if runtimeConfig.APIURL != defaultAPIURL {
		t.Fatalf("APIURL: got %q, want production default", runtimeConfig.APIURL)
	}
}

func TestCheckSkillFeedbackAuth_UsesEnvironmentWithoutSavedConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QMAX_TOKEN", "environment-auth-placeholder")

	if err := checkSkillFeedbackAuth(); err != nil {
		t.Fatalf("checkSkillFeedbackAuth failed: %v", err)
	}

	path, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath failed: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("authentication readiness check must not create a config file")
	}
}

func TestCheckSkillFeedbackAuth_RejectsMissingAuthentication(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("QMAX_TOKEN", "")

	if err := checkSkillFeedbackAuth(); err == nil {
		t.Fatal("expected missing authentication to fail readiness check")
	}
}

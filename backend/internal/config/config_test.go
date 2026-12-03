package config

import (
	"net/url"
	"strings"
	"testing"
)

// base sets every required setting except the database ones.
func base(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"BASE_URL":             "https://localhost:8443",
		"GOOGLE_CLIENT_ID":     "id",
		"GOOGLE_CLIENT_SECRET": "secret",
		"ALLOWED_EMAIL":        "user@example.com",
		"TOKEN_KEY":            "key",
		// Cleared so the developer's own environment can't leak in.
		"MONGODB_URI": "", "MONGODB_HOST": "", "MONGODB_PORT": "", "MONGODB_DATABASE": "",
		"MONGODB_USER": "", "MONGODB_PASSWORD": "", "MONGODB_AUTH_SOURCE": "",
		"ADMIN_USER": "", "ADMIN_PASSWORD": "",
	} {
		t.Setenv(k, v)
	}
}

func TestMongoFromSeparateSettings(t *testing.T) {
	base(t)
	t.Setenv("MONGODB_HOST", "10.0.0.5")
	t.Setenv("MONGODB_PORT", "27999")
	t.Setenv("MONGODB_USER", "encomendas")
	t.Setenv("MONGODB_PASSWORD", "p@ss:w/rd?#")

	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(c.MongoURI)
	if err != nil {
		t.Fatalf("built URI doesn't parse: %v", err)
	}
	pw, _ := u.User.Password()
	if u.Host != "10.0.0.5:27999" || u.Path != "/encomendas" || u.User.Username() != "encomendas" ||
		pw != "p@ss:w/rd?#" || u.Query().Get("authSource") != "encomendas" {
		t.Errorf("built URI %q", c.MongoURI)
	}
}

func TestMongoDefaults(t *testing.T) {
	base(t)
	t.Setenv("MONGODB_HOST", "db.local")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.MongoURI != "mongodb://db.local:27017/encomendas" {
		t.Errorf("URI = %q", c.MongoURI)
	}
}

func TestMongoURIAsIs(t *testing.T) {
	base(t)
	t.Setenv("MONGODB_URI", "mongodb://127.0.0.1:27017/encomendas")
	c, err := Load()
	if err != nil || c.MongoURI != "mongodb://127.0.0.1:27017/encomendas" {
		t.Errorf("URI = %q, %v", c.MongoURI, err)
	}
}

func TestMongoSettingErrors(t *testing.T) {
	cases := map[string]map[string]string{
		"no host or URI":    {},
		"both host and URI": {"MONGODB_HOST": "h", "MONGODB_URI": "mongodb://h/db"},
		"bad port":          {"MONGODB_HOST": "h", "MONGODB_PORT": "abc"},
		"port out of range": {"MONGODB_HOST": "h", "MONGODB_PORT": "70000"},
		"user, no password": {"MONGODB_HOST": "h", "MONGODB_USER": "u"},
		"password, no user": {"MONGODB_HOST": "h", "MONGODB_PASSWORD": "p"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			base(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestMissingSettingsAreNamed(t *testing.T) {
	base(t)
	t.Setenv("TOKEN_KEY", "")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "MONGODB_HOST") || !strings.Contains(err.Error(), "TOKEN_KEY") {
		t.Errorf("error = %v", err)
	}
}

func TestAdminSettings(t *testing.T) {
	cases := []struct {
		name, user, password string
		ok, enabled          bool
	}{
		{"off", "", "", true, false},
		{"on", "admin", "correct-horse-battery", true, true},
		{"user only", "admin", "", false, false},
		{"password only", "", "correct-horse-battery", false, false},
		{"password too short", "admin", "short-pw", false, false},
		{"12 characters is enough", "admin", "exactly12chr", true, true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			base(t)
			t.Setenv("MONGODB_HOST", "db.local")
			t.Setenv("ADMIN_USER", tt.user)
			t.Setenv("ADMIN_PASSWORD", tt.password)
			c, err := Load()
			if (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok=%v", err, tt.ok)
			}
			if err == nil && c.AdminEnabled() != tt.enabled {
				t.Errorf("AdminEnabled = %v", c.AdminEnabled())
			}
		})
	}
}

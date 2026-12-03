// Package config reads the server's settings from environment variables.
// Nothing about a particular installation (addresses, ports, accounts) is
// built in: everything comes from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
)

type Config struct {
	// MongoURI is the full connection string, built from the MONGODB_*
	// settings (or taken as is from MONGODB_URI).
	MongoURI   string
	ListenAddr string // LISTEN_ADDR, default 127.0.0.1:8080
	// BaseURL is the address the app is opened at, without a trailing
	// slash: http://localhost:8080 in development, or the HTTPS address in
	// front of the app's port in production. It builds the OAuth redirect address and the link inside each calendar
	// event.
	BaseURL            string
	GoogleClientID     string
	GoogleClientSecret string
	AllowedEmail       string // the only Google account that may log in
	TokenKey           string // base64 of 32 bytes; see internal/secret

	// ADMIN_USER and ADMIN_PASSWORD enable the read-only admin sign-in at
	// /#/admin. Both empty: admin sign-in is off.
	AdminUser     string
	AdminPassword string
}

// MinAdminPasswordLength is the shortest ADMIN_PASSWORD accepted.
const MinAdminPasswordLength = 12

// AdminEnabled reports whether admin sign-in is configured.
func (c Config) AdminEnabled() bool { return c.AdminUser != "" }

// Secure reports whether cookies should carry the Secure flag.
func (c Config) Secure() bool { return strings.HasPrefix(c.BaseURL, "https://") }

// Load reads the environment. The database and every Google setting are
// required: without them there is no data or no login, and the app must
// not run open.
func Load() (Config, error) {
	c := Config{
		ListenAddr:         envOr("LISTEN_ADDR", "127.0.0.1:8080"),
		BaseURL:            strings.TrimRight(os.Getenv("BASE_URL"), "/"),
		GoogleClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		AllowedEmail:       strings.TrimSpace(os.Getenv("ALLOWED_EMAIL")),
		TokenKey:           os.Getenv("TOKEN_KEY"),
		AdminUser:          strings.TrimSpace(os.Getenv("ADMIN_USER")),
		AdminPassword:      os.Getenv("ADMIN_PASSWORD"),
	}

	var missing []string
	for name, value := range map[string]string{
		"BASE_URL":             c.BaseURL,
		"GOOGLE_CLIENT_ID":     c.GoogleClientID,
		"GOOGLE_CLIENT_SECRET": c.GoogleClientSecret,
		"ALLOWED_EMAIL":        c.AllowedEmail,
		"TOKEN_KEY":            c.TokenKey,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if os.Getenv("MONGODB_URI") == "" && os.Getenv("MONGODB_HOST") == "" {
		missing = append(missing, "MONGODB_HOST")
	}
	if len(missing) > 0 {
		sort.Strings(missing) // map order is random; keep the message stable
		return c, fmt.Errorf("missing environment variables %v (see backend/.env.example or infra/app.env.example)", missing)
	}

	u, err := url.Parse(c.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return c, errors.New("BASE_URL must look like http://localhost:8080 or https://host, with no path")
	}

	c.MongoURI, err = mongoURI()
	if err != nil {
		return c, err
	}

	if (c.AdminUser == "") != (c.AdminPassword == "") {
		return c, errors.New("set both ADMIN_USER and ADMIN_PASSWORD, or neither (admin sign-in off)")
	}
	if c.AdminEnabled() && len([]rune(c.AdminPassword)) < MinAdminPasswordLength {
		return c, fmt.Errorf("ADMIN_PASSWORD must be at least %d characters", MinAdminPasswordLength)
	}
	return c, nil
}

// mongoURI builds the MongoDB connection string from separate settings:
//
//	MONGODB_HOST         the server's address (required), e.g. the NAS's IP
//	MONGODB_PORT         default 27017
//	MONGODB_DATABASE     default encomendas
//	MONGODB_USER         the app's database user (with MONGODB_PASSWORD)
//	MONGODB_PASSWORD     any characters; encoded here, so no URL-escaping needed
//	MONGODB_AUTH_SOURCE  where the user is defined, default: MONGODB_DATABASE
//
// MONGODB_URI can be given instead, as a complete connection string (handy
// for local development and tests); it can't be combined with MONGODB_HOST.
func mongoURI() (string, error) {
	uri, host := os.Getenv("MONGODB_URI"), os.Getenv("MONGODB_HOST")
	if uri != "" {
		if host != "" {
			return "", errors.New("set either MONGODB_URI or MONGODB_HOST (with MONGODB_PORT etc.), not both")
		}
		return uri, nil
	}

	port := envOr("MONGODB_PORT", "27017")
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("MONGODB_PORT must be a port number, got %q", port)
	}
	database := envOr("MONGODB_DATABASE", "encomendas")
	user, password := os.Getenv("MONGODB_USER"), os.Getenv("MONGODB_PASSWORD")
	if (user == "") != (password == "") {
		return "", errors.New("set both MONGODB_USER and MONGODB_PASSWORD, or neither")
	}

	u := url.URL{Scheme: "mongodb", Host: net.JoinHostPort(host, port), Path: "/" + database}
	if user != "" {
		u.User = url.UserPassword(user, password)
		u.RawQuery = url.Values{"authSource": {envOr("MONGODB_AUTH_SOURCE", database)}}.Encode()
	}
	return u.String(), nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

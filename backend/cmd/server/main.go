// Command server runs the crochet orders app: the JSON API, Google
// sign-in, the calendar sync worker and the embedded web app (the frontend
// build in backend/web/dist, made by `make web`).
//
// Configuration comes from environment variables; see internal/config and
// backend/.env.example. `make run` loads them from backend/.env.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/api"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/auth"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/config"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/syncer"
	"github.com/rafael-aba/encomendas-crochet/backend/web"
)

func main() {
	// `server healthcheck` is for the container's health check: the final
	// image has no shell or curl, so the binary checks itself.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	box, err := secret.New(cfg.TokenKey)
	if err != nil {
		return err
	}

	// SIGTERM is what Docker sends to stop a container; Ctrl-C sends SIGINT.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	openCtx, cancelOpen := context.WithTimeout(ctx, 30*time.Second)
	st, err := store.Open(openCtx, cfg.MongoURI)
	cancelOpen()
	if err != nil {
		// Exiting lets the container's restart policy try again, e.g. when
		// the NAS boots and MongoDB isn't up yet.
		return err
	}
	defer st.Close(context.Background())
	if created := st.Created(); len(created) > 0 {
		log.Info("database set up", "database", st.Name(), "created", created)
	}
	if email := st.Migrated(); email != "" {
		log.Info("moved the single-user data to the first user", "email", email)
	}
	log.Info("database ready", "database", st.Name())
	if os.Getenv("ALLOWED_EMAIL") != "" {
		log.Warn("ALLOWED_EMAIL is no longer used: any Google account can sign in; remove the setting")
	}

	oauthCfg := &oauth2.Config{
		ClientID:     cfg.GoogleClientID,
		ClientSecret: cfg.GoogleClientSecret,
		Endpoint:     google.Endpoint,
		RedirectURL:  cfg.BaseURL + "/auth/callback",
	}

	worker := syncer.New(st, box, cfg.BaseURL, log, func(refreshToken string) (gcal.Calendar, error) {
		return gcal.NewClient(ctx, oauthCfg, refreshToken)
	})
	authn := auth.New(auth.Config{
		OAuth:         oauthCfg,
		Secure:        cfg.Secure(),
		UserinfoURL:   auth.GoogleUserinfoURL,
		AdminUser:     cfg.AdminUser,
		AdminPassword: cfg.AdminPassword,
	}, st, box, log, worker.Nudge)

	srv := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: api.New(api.Deps{
			Store: st, Log: log, Static: web.Dist(), Auth: authn, Nudge: worker.Nudge,
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// The sync worker stops when ctx is cancelled; wg lets shutdown wait for
	// it, so the database isn't closed under a sync in progress. (Expired
	// sessions need no job: MongoDB's TTL index deletes them.)
	var wg sync.WaitGroup
	wg.Go(func() { worker.Run(ctx) })

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", "http://"+cfg.ListenAddr, "base_url", cfg.BaseURL, "admin_sign_in", cfg.AdminEnabled())
		errc <- srv.ListenAndServe()
	}()

	select {
	case err = <-errc:
		stop() // stop the background jobs too
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := srv.Shutdown(shutdownCtx); e != nil && !errors.Is(e, http.ErrServerClosed) {
			err = e
		}
	}
	wg.Wait()
	return err
}

// healthcheck GETs /healthz on the port the server listens on (from
// LISTEN_ADDR, like the server itself) and returns the exit code: 0 healthy.
func healthcheck() int {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bad LISTEN_ADDR:", err)
		return 1
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1" // listening on all interfaces: ask over loopback
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "unhealthy:", err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "unhealthy: HTTP", resp.StatusCode)
		return 1
	}
	return 0
}

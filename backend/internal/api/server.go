// Package api is the HTTP layer: JSON handlers for orders on top of the
// store, plus the routes for sign-in and the frontend.
package api

import (
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/auth"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// Deps is what the HTTP layer needs from the rest of the app.
type Deps struct {
	Store  *store.Store
	Log    *slog.Logger
	Static fs.FS      // the built frontend
	Auth   *auth.Auth // sign-in routes and the session check for /api
	Nudge  func()     // wakes the sync worker after an order changes
}

type server struct {
	st    *store.Store
	log   *slog.Logger
	nudge func()
}

// New returns the app's HTTP handler:
//
//	/auth/*   Google sign-in and admin sign-in (public)
//	/api/*    the JSON API (needs a session; read-only for the admin)
//	/healthz  liveness (public)
//	/         the frontend's static files (public: the page shell holds no
//	          data, and the manifest and icons must load before login)
func New(d Deps) http.Handler {
	s := &server{st: d.Store, log: d.Log, nudge: d.Nudge}
	if s.nudge == nil {
		s.nudge = func() {}
	}

	// Go's standard router matches on method and path; {id} is read with
	// r.PathValue("id").
	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", s.me)
	api.HandleFunc("GET /api/orders", s.listOrders)
	api.HandleFunc("POST /api/orders", s.createOrder)
	api.HandleFunc("GET /api/orders/{id}", s.getOrder)
	api.HandleFunc("PUT /api/orders/{id}", s.updateOrder)
	api.HandleFunc("PATCH /api/orders/{id}/status", s.updateOrderStatus)
	api.HandleFunc("DELETE /api/orders/{id}", s.deleteOrder)
	api.HandleFunc("POST /api/orders/{id}/sync", s.retrySync)
	// Unknown /api paths answer in JSON like the rest of the API.
	api.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "Rota não encontrada.")
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /auth/login", d.Auth.Login)
	mux.HandleFunc("GET /auth/callback", d.Auth.Callback)
	mux.HandleFunc("POST /auth/logout", d.Auth.Logout)
	mux.HandleFunc("GET /auth/admin-login", d.Auth.AdminStatus)
	mux.HandleFunc("POST /auth/admin-login", d.Auth.AdminLogin)
	// Every /api request needs a session; admin sessions are read-only.
	mux.Handle("/api/", d.Auth.RequireSession(auth.ReadOnlyForAdmin(api)))
	mux.Handle("/", staticHandler(d.Static))

	return s.logRequests(mux)
}

// logRequests writes one log line per request with its status and duration.
// Only the path is logged: /auth/callback's query string holds the one-time
// code from Google.
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" && rec.status == http.StatusOK {
			return // the container health check calls this every 30 s
		}
		s.log.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

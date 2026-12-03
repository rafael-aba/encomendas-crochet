package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
)

// errorBody is the shape of every error response. Messages are in Portuguese
// because the frontend shows them to the user as they are. Fields maps a
// JSON field name to what is wrong with it, for validation errors.
type errorBody struct {
	Error  string            `json:"error"`
	Fields map[string]string `json:"fields,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorBody{Error: message})
}

func (s *server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeError(w, http.StatusInternalServerError, "Algo deu errado. Tente de novo.")
}

// errBadContentType means the request body was not sent as JSON.
var errBadContentType = errors.New("content type must be application/json")

const maxBodyBytes = 64 << 10 // an order is a few hundred bytes

// decodeJSON reads one JSON object from the request body into dst.
//
// It insists on Content-Type: application/json. A plain HTML form on
// another site can only send form or text content types, so this rule
// (with the SameSite session cookie) stops cross-site requests from
// changing orders.
func decodeJSON(r *http.Request, dst any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errBadContentType
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if dec.More() {
		return errors.New("invalid JSON: more than one value in the body")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("invalid JSON: trailing data after the object")
	}
	return nil
}

// readJSON decodes the body and writes the error response itself when that
// fails; handlers return straight away if it reports false.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := decodeJSON(r, dst)
	switch {
	case err == nil:
		return true
	case errors.Is(err, errBadContentType):
		writeError(w, http.StatusUnsupportedMediaType, "Envie os dados como JSON (Content-Type: application/json).")
	default:
		writeError(w, http.StatusBadRequest, "Dados inválidos: "+err.Error())
	}
	return false
}

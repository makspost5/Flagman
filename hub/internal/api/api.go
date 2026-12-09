// Package api writes the JSON answers of /api/v1 in the shape the hub protocol fixes
// (docs/hub/protocol.md, "Errors").
package api

import (
	"encoding/json"
	"net/http"
)

// JSON writes v with the given status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorBody struct {
	Error errorInfo `json:"error"`
}

type errorInfo struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Field   *string        `json:"field"`
	Details map[string]any `json:"details"`
}

// Error writes {"error": {...}} without a field or details.
func Error(w http.ResponseWriter, status int, code, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	JSON(w, status, errorBody{errorInfo{Code: code, Message: message}})
}

// Unauthorized is the answer to a request without valid credentials.
func Unauthorized(w http.ResponseWriter) {
	Error(w, http.StatusUnauthorized, "unauthorized", "sign in first")
}

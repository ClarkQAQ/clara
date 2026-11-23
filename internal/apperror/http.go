package apperror

import "net/http"

const HTTPCodeHeader = "Clara-Error-Code"

// WriteHTTP sends a public error using the existing plain-text HTTP error format.
func WriteHTTP(w http.ResponseWriter, status int, reason, message string) {
	w.Header().Set(HTTPCodeHeader, reason)
	http.Error(w, message, status)
}

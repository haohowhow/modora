package release

import (
	"net/http"
)

// Error is a structured API error raised by the release service.
type Error struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
	Cause   error
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Unwrap exposes the underlying error for server-side inspection without
// leaking raw details in serialized client messages.
func (e *Error) Unwrap() error { return e.Cause }

func apiError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func apiErrorDetail(status int, code, message string, details map[string]any) *Error {
	return &Error{Status: status, Code: code, Message: message, Details: details}
}

func notFound(code, message string) *Error {
	return apiError(http.StatusNotFound, code, message)
}

func badRequest(code, message string) *Error {
	return apiError(http.StatusBadRequest, code, message)
}

func conflict(code, message string) *Error {
	return apiError(http.StatusConflict, code, message)
}

func unprocessable(code, message string) *Error {
	return apiError(http.StatusUnprocessableEntity, code, message)
}

func internalError(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR", Message: "internal server error", Cause: err}
}

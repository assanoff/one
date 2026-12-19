// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/assanoff/one/config"
)

// apiError is an error with its HTTP status and code: the same JSON as
// one --json writes.
type apiError struct {
	status int
	code   string
	exit   int
	msg    string
	retry  int // seconds, for Retry-After
}

func (e *apiError) Error() string { return e.msg }

func errUsage(format string, a ...any) error {
	return &apiError{http.StatusBadRequest, "USAGE", 2, fmt.Sprintf(format, a...), 0}
}

func errUnauthenticated(msg string) error {
	return &apiError{http.StatusUnauthorized, "UNAUTHENTICATED", 5, msg, 0}
}

func errForbidden(format string, a ...any) error {
	return &apiError{http.StatusForbidden, "FORBIDDEN", 5, fmt.Sprintf(format, a...), 0}
}

func errNotFound(format string, a ...any) error {
	return &apiError{http.StatusNotFound, "NOT_FOUND", 4, fmt.Sprintf(format, a...), 0}
}

func errNotImplemented(format string, a ...any) error {
	return &apiError{http.StatusNotImplemented, "NOT_IMPLEMENTED", 1, fmt.Sprintf(format, a...), 0}
}

func errRateLimited(retry int) error {
	return &apiError{
		http.StatusTooManyRequests, "RATE_LIMITED", 5,
		"слишком много неверных ключей с этого адреса: подождите", retry,
	}
}

// asAPI maps any error to its HTTP form.
func asAPI(err error) *apiError {
	if e, ok := errors.AsType[*apiError](err); ok {
		return e
	}
	msg := err.Error()
	switch {
	case errors.Is(err, config.ErrNotFound):
		return &apiError{http.StatusNotFound, "NOT_FOUND", 4, msg, 0}
	case errors.Is(err, config.ErrRefused):
		return &apiError{http.StatusConflict, "REFUSED", 5, msg, 0}
	case errors.Is(err, ErrBusy):
		return &apiError{http.StatusServiceUnavailable, "BUSY", 1, msg, 5}
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return &apiError{http.StatusGatewayTimeout, "TIMEOUT", 1, msg, 0}
	}
	return &apiError{http.StatusInternalServerError, "ERROR", 1, msg, 0}
}

// ErrorBody is the JSON of an error.
type ErrorBody struct {
	Error struct {
		Code     string `json:"code"`
		ExitCode int    `json:"exit_code"`
		Message  string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, e *apiError) {
	var body ErrorBody
	body.Error.Code, body.Error.ExitCode, body.Error.Message = e.code, e.exit, e.msg
	if e.retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.retry))
	}
	writeJSON(w, e.status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

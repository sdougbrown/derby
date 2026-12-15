package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type contextKey string

const requestIDKey contextKey = "request_id"

type APIError struct {
	Status  int
	Code    string
	Message string
	Details any
	Err     error
}

type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Details   any    `json:"details,omitempty"`
	RequestID string `json:"request_id"`
}

type SuccessEnvelope struct {
	Data any `json:"data"`
}

const maxRequestIDLength = 128

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Code, e.Err)
	}
	return e.Code
}

func RequestID(ctx context.Context) string {
	requestID, _ := ctx.Value(requestIDKey).(string)
	return requestID
}

func DecodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) *APIError {
	if r.Body == nil {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body is required"}
	}
	body := http.MaxBytesReader(w, r.Body, maxBytes)
	defer body.Close()
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		var syntaxErr *json.SyntaxError
		switch {
		case errors.As(err, &maxErr):
			return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_body_too_large", Message: "request body exceeds the configured limit"}
		case errors.Is(err, io.EOF):
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body is required"}
		case errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "unexpected EOF"):
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body is truncated"}
		case errors.As(err, &syntaxErr):
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body must be valid JSON"}
		default:
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body must match the expected schema", Err: err}
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body must contain a single JSON value"}
	}
	return nil
}

func WriteData(w http.ResponseWriter, r *http.Request, status int, data any) {
	writeJSON(w, r, status, SuccessEnvelope{Data: data})
}

func WriteError(w http.ResponseWriter, r *http.Request, apiErr *APIError) {
	status := http.StatusInternalServerError
	if apiErr != nil && apiErr.Status != 0 {
		status = apiErr.Status
	}
	code := "internal_error"
	message := "internal server error"
	var details any
	if apiErr != nil {
		if apiErr.Code != "" {
			code = apiErr.Code
		}
		if apiErr.Message != "" {
			message = apiErr.Message
		}
		details = apiErr.Details
	}
	writeJSON(w, r, status, ErrorEnvelope{Error: ErrorBody{Code: code, Message: message, Details: details, RequestID: RequestID(r.Context())}})
}

func WithRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if requestID == "" || len(requestID) > maxRequestIDLength {
			requestID = newRequestID()
		}
		ctx := context.WithValue(r.Context(), requestIDKey, requestID)
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", RequestID(r.Context()))
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func newRequestID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("req_%d", time.Now().UnixNano())
	}
	return "req_" + hex.EncodeToString(raw[:])
}

func withConcurrencyLimit(next http.Handler, limit int) http.Handler {
	if limit <= 0 {
		return next
	}
	sem := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-r.Context().Done():
			WriteError(w, r, &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: "request cancelled before execution"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

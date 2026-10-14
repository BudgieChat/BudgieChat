// Package httpx has the JSON helpers every handler uses.
// Errors look like {"error": "code", "message": "text for people"}.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
)

const maxBody = 1 << 20

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func Error(w http.ResponseWriter, status int, code, msg string) {
	JSON(w, status, map[string]string{"error": code, "message": msg})
}

// Internal logs err and hides it from the client.
func Internal(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	Error(w, http.StatusInternalServerError, "internal", "something went wrong")
}

// Decode reads a JSON body into v; an empty body leaves v as it is.
// On failure it writes a 400 and returns false.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) {
		Error(w, http.StatusBadRequest, "bad_request", "body is not valid json")
		return false
	}
	return true
}

func NotFound(w http.ResponseWriter) {
	Error(w, http.StatusNotFound, "not_found", "not found")
}

// PathID parses the {name} part of the path. On failure it writes a 404 and returns false.
func PathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		NotFound(w)
		return 0, false
	}
	return id, true
}

// ID is an int64 that travels as a JSON string, like every id in the API.
type ID int64

func (id *ID) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return errors.New("id must be a positive number in a string")
	}
	*id = ID(n)
	return nil
}

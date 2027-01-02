package frontend

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, s.deps.MaxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

const malformedID = "22P02"

func (s *Server) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	var fromDatabase interface{ SQLState() string }
	switch {
	case errors.As(err, &fromDatabase) && fromDatabase.SQLState() == malformedID:
		writeError(w, http.StatusBadRequest, "tenant_id and memory ids must be UUIDs")
	case errors.Is(err, errForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, models.ErrQuotaExceeded):
		writeError(w, http.StatusInsufficientStorage, "memory quota exceeded")
	case errors.Is(err, models.ErrNotFound):
		writeError(w, http.StatusNotFound, "resource not found")
	case errors.Is(err, models.ErrConflict):
		writeError(w, http.StatusConflict, "version conflict")
	case errors.Is(err, models.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.deps.Logger.Error("request failed", "request_id", w.Header().Get(headerRequestID), "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func newID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

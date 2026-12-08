package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/GentleKingson/ocservia/control-plane/internal/auth"
	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/operations"
	tracecontext "github.com/GentleKingson/ocservia/control-plane/internal/platform/telemetry"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

type requestIDKey struct{}

func pageSize(r *http.Request, fallback int) (int, bool) {
	value := r.URL.Query().Get("page_size")
	if value == "" {
		return fallback, true
	}
	parsed, err := strconv.Atoi(value)
	return parsed, err == nil && parsed >= 1 && parsed <= 200
}

func parseOptionalUUIDv7(value string) (uuid.UUID, bool) {
	if value == "" {
		return uuid.Nil, true
	}
	id, err := parseUUIDv7(value)
	return id, err == nil
}

func requirePathUUIDv7(w http.ResponseWriter, r *http.Request, param, suffix string) (uuid.UUID, bool) {
	raw := r.PathValue(param)
	if suffix != "" {
		raw = strings.TrimSuffix(raw, suffix)
	}
	id, err := parseUUIDv7(raw)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-id", "Invalid identifier", param+" must be a UUIDv7")
		return uuid.Nil, false
	}
	return id, true
}

func parseExpectedRevision(ifMatch string, explicit *int64, minValue int64) (int64, bool) {
	var header *int64
	if ifMatch != "" {
		if len(ifMatch) < 3 || ifMatch[0] != '"' || ifMatch[len(ifMatch)-1] != '"' {
			return 0, false
		}
		value := ifMatch[1 : len(ifMatch)-1]
		if strings.ContainsRune(value, '"') || !strings.HasPrefix(value, "revision-") {
			return 0, false
		}
		parsed, err := strconv.ParseInt(strings.TrimPrefix(value, "revision-"), 10, 64)
		if err != nil || parsed < minValue {
			return 0, false
		}
		header = &parsed
	}
	if explicit != nil && *explicit < minValue {
		return 0, false
	}
	if explicit != nil && header != nil && *explicit != *header {
		return 0, false
	}
	if explicit != nil {
		return *explicit, true
	}
	if header != nil {
		return *header, true
	}
	return 0, false
}

func writeCursorPage[T any](w http.ResponseWriter, items []T, hasMore bool, cursorOf func(T) string) {
	page := map[string]any{"has_more": hasMore}
	if hasMore && len(items) > 0 {
		page["next_cursor"] = cursorOf(items[len(items)-1])
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "page": page})
}

func writeAcceptedOperation(w http.ResponseWriter, op operations.Operation, replayed, withETag bool) {
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.Header().Set("Location", "/api/v1/operations/"+op.ID)
	if withETag {
		w.Header().Set("ETag", fmt.Sprintf("\"revision-%d\"", op.Version))
	}
	writeJSON(w, http.StatusAccepted, op)
}

func writeCommonDomainError(w http.ResponseWriter, r *http.Request, err error, notFoundDetail string) bool {
	switch {
	case errors.Is(err, auth.ErrForbidden):
		writeProblem(w, r, http.StatusForbidden, "https://ocservia.dev/problems/forbidden", "Access denied", "the session or resource authority is no longer valid")
		return true
	case errors.Is(err, database.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "https://ocservia.dev/problems/not-found", "Resource not found", notFoundDetail)
		return true
	default:
		return false
	}
}

// decodeStrictJSON is the single request-body decoder for JSON endpoints.
// The media type must be application/json (parameters such as charset are
// allowed) so a form or text payload cannot ride through a JSON parser,
// unknown fields and anything after the first JSON value are rejected, and
// the error response is already written when it returns false.
func decodeStrictJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeProblem(w, r, http.StatusUnsupportedMediaType, "https://ocservia.dev/problems/unsupported-media-type", "Unsupported media type", "Content-Type must be application/json")
		return false
	}
	// limitBody has already bounded the request. Reject malformed input bytes,
	// while keeping the legacy replacement of unpaired escaped surrogates.
	body, err := io.ReadAll(r.Body)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeProblem(w, r, http.StatusRequestEntityTooLarge, "https://ocservia.dev/problems/request-too-large", "Request too large", "request body exceeds the size limit")
		return false
	}
	if err != nil || !utf8.Valid(body) {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-request", "Invalid request", "request body must be valid UTF-8 JSON")
		return false
	}
	// Check member names before case folding: distinct spellings of a known
	// field are allowed, but an exact repeated name in any object is not.
	decoder := jsontext.NewDecoder(bytes.NewReader(body), jsontext.AllowInvalidUTF8(true))
	var end int64
	for {
		var token jsontext.Token
		token, err = decoder.ReadToken()
		if err != nil {
			break
		}
		if token.Kind() == '0' {
			// The legacy Token scan stopped at a number outside float64 range.
			if _, err = token.Float(); err != nil {
				break
			}
		}
		if end == 0 && decoder.StackDepth() == 0 {
			end = decoder.InputOffset()
		}
	}
	if errors.Is(err, jsontext.ErrDuplicateName) {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-request", "Invalid request", "request body must not repeat an object member")
		return false
	}
	if end == 0 || jsonv2.Unmarshal(body[:end], target, json.DefaultOptionsV1(), jsonv2.RejectUnknownMembers(true)) != nil {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-request", "Invalid request", "request body is invalid")
		return false
	}
	if !errors.Is(err, io.EOF) || decoder.InputOffset() != end {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-request", "Invalid request", "request body must contain one JSON value")
		return false
	}
	return true
}

func parseUUIDv7(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id.Version() != 7 {
		return uuid.Nil, errors.New("not UUIDv7")
	}
	return id, nil
}

func requireIdempotencyKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/idempotency-key-required", "Idempotency key is required", "Idempotency-Key must be provided")
		return "", false
	}
	return key, true
}

func requestID(r *http.Request) string {
	value, _ := r.Context().Value(requestIDKey{}).(string)
	return value
}

func randomID() string {
	var data [16]byte
	rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

func requestTraceparent(r *http.Request) string {
	span := trace.SpanContextFromContext(r.Context())
	if !span.IsValid() {
		return tracecontext.NewTraceparent()
	}
	// Only the sampled bit has historically been forwarded to commands.
	return tracecontext.Traceparent(span.WithTraceFlags(span.TraceFlags() & trace.FlagsSampled))
}

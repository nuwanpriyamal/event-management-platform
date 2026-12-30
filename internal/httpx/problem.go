package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
)

// Problem is an RFC 9457 problem document. Code is a stable, machine-readable
// reason that clients branch on (room_conflict, version_mismatch, ...).
type Problem struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	Details any    `json:"details,omitempty"`
}

func (p *Problem) Error() string { return fmt.Sprintf("%d %s: %s", p.Status, p.Code, p.Detail) }

// NewProblem builds a problem.
func NewProblem(status int, code, detail string) *Problem {
	return &Problem{
		Type:   "https://errors.events.local/" + code,
		Title:  http.StatusText(status),
		Status: status,
		Code:   code,
		Detail: detail,
	}
}

// WithDetails attaches structured details.
func (p *Problem) WithDetails(d any) *Problem { p.Details = d; return p }

// Common problems.
func BadRequest(detail string) *Problem { return NewProblem(400, "bad_request", detail) }
func Validation(detail string) *Problem { return NewProblem(422, "validation", detail) }
func NotFound(what string) *Problem     { return NewProblem(404, "not_found", what+" not found") }
func Forbidden(perm string) *Problem {
	return NewProblem(403, "forbidden", "missing permission "+perm)
}
func Unauthenticated() *Problem {
	return NewProblem(401, "unauthenticated", "a valid session token is required")
}

// WriteProblem writes p, or a 500 for any other error.
func WriteProblem(w http.ResponseWriter, r *http.Request, err error) {
	var p *Problem
	if !errors.As(err, &p) {
		slog.ErrorContext(r.Context(), "internal error", "err", err, "path", r.URL.Path)
		p = NewProblem(500, "internal", "internal server error")
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// DecodeJSON strictly decodes a request body.
func DecodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return BadRequest("invalid JSON body: " + err.Error())
	}
	return nil
}

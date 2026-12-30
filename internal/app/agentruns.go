package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nuwanpriyamal/event-management-platform/internal/authn"
	"github.com/nuwanpriyamal/event-management-platform/internal/authz"
	"github.com/nuwanpriyamal/event-management-platform/internal/copilot"
	"github.com/nuwanpriyamal/event-management-platform/internal/httpx"
)

// Agent runs are owned by the user who started them; the agent acts with
// that user's own session token, so it can do exactly what they can and no more.

type startRunInput struct {
	EventID string `json:"event_id"`
	Message string `json:"message"`
}

func (a *App) startRun(w http.ResponseWriter, r *http.Request) {
	if a.Copilot == nil {
		httpx.WriteProblem(w, r, httpx.NewProblem(503, "agent_unavailable", "the agent is not configured on this server"))
		return
	}
	var in startRunInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if in.Message == "" || (in.EventID != "" && !isUUID(in.EventID)) {
		httpx.WriteProblem(w, r, httpx.Validation("message is required and event_id must be an id"))
		return
	}
	id, err := a.Copilot.Start(r.Context(), caller(r.Context()).ID, authn.TokenFrom(r), in.EventID, in.Message)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	v, err := a.Copilot.Get(r.Context(), caller(r.Context()).ID, id, 0)
	if err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	authz.Respond(w, r, 201, v)
}

func (a *App) runErr(err error) error {
	switch {
	case errors.Is(err, copilot.ErrNotFound):
		return httpx.NotFound("agent run")
	case errors.Is(err, copilot.ErrNotPending):
		return httpx.NewProblem(409, "not_pending", err.Error())
	case errors.Is(err, copilot.ErrBadConfirm):
		return httpx.NewProblem(422, "confirmation_required", err.Error())
	case errors.Is(err, copilot.ErrNotLive):
		return httpx.NewProblem(409, "run_not_active", err.Error())
	}
	return err
}

func (a *App) copilotOr503(w http.ResponseWriter, r *http.Request) bool {
	if a.Copilot == nil {
		httpx.WriteProblem(w, r, httpx.NewProblem(503, "agent_unavailable", "the agent is not configured on this server"))
		return false
	}
	return true
}

func afterParam(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("after"))
	if n < 0 {
		return 0
	}
	return n
}

func (a *App) getRun(w http.ResponseWriter, r *http.Request) {
	if !a.copilotOr503(w, r) {
		return
	}
	v, err := a.Copilot.Get(r.Context(), caller(r.Context()).ID, chi.URLParam(r, "runID"), afterParam(r))
	if err != nil {
		httpx.WriteProblem(w, r, a.runErr(err))
		return
	}
	authz.Respond(w, r, 200, v)
}

// streamRun sends the run's log as server-sent events over this same HTTP
// API (fetch + ReadableStream on the client, so the session header is sent
// like any other request). The log is the source of truth: a client that
// reconnects passes ?after=<last seq seen> and misses nothing.
func (a *App) streamRun(w http.ResponseWriter, r *http.Request) {
	if !a.copilotOr503(w, r) {
		return
	}
	user, runID, after := caller(r.Context()).ID, chi.URLParam(r, "runID"), afterParam(r)
	if _, err := a.Copilot.Get(r.Context(), user, runID, after); err != nil {
		httpx.WriteProblem(w, r, a.runErr(err))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteProblem(w, r, httpx.NewProblem(500, "no_streaming", "streaming unsupported"))
		return
	}
	notify, unsubscribe := a.Copilot.Subscribe(runID)
	defer unsubscribe()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	flusher.Flush()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		v, err := a.Copilot.Get(r.Context(), user, runID, after)
		if err != nil {
			return
		}
		for _, ev := range v.Events {
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, jsonString(ev))
			after = ev.Seq
		}
		flusher.Flush()
		if v.Status != "running" && v.Status != "awaiting_approval" && len(v.Events) == 0 {
			fmt.Fprint(w, "event: end\ndata: {}\n\n")
			flusher.Flush()
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-notify:
		case <-keepalive.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case <-time.After(2 * time.Second):
			// Safety net for runs on another replica: re-read the log.
		}
	}
}

type runMessageInput struct {
	Text string `json:"text"`
}

func (a *App) sendRunMessage(w http.ResponseWriter, r *http.Request) {
	if !a.copilotOr503(w, r) {
		return
	}
	var in runMessageInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if in.Text == "" {
		httpx.WriteProblem(w, r, httpx.Validation("text is required"))
		return
	}
	if err := a.Copilot.Send(caller(r.Context()).ID, chi.URLParam(r, "runID"), in.Text); err != nil {
		httpx.WriteProblem(w, r, a.runErr(err))
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

type decisionInput struct {
	ProposalID string  `json:"proposal_id"`
	Decision   string  `json:"decision"`
	Reason     *string `json:"reason"`
	Confirm    *string `json:"confirm"`
}

func (a *App) decideRun(w http.ResponseWriter, r *http.Request) {
	if !a.copilotOr503(w, r) {
		return
	}
	var in decisionInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteProblem(w, r, err)
		return
	}
	if in.Decision != "approve" && in.Decision != "deny" {
		httpx.WriteProblem(w, r, httpx.Validation(`decision must be "approve" or "deny"`))
		return
	}
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	if err := a.Copilot.Decide(caller(r.Context()).ID, chi.URLParam(r, "runID"), in.ProposalID, in.Decision == "approve", deref(in.Reason), deref(in.Confirm)); err != nil {
		httpx.WriteProblem(w, r, a.runErr(err))
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (a *App) cancelRun(w http.ResponseWriter, r *http.Request) {
	if !a.copilotOr503(w, r) {
		return
	}
	if err := a.Copilot.Cancel(caller(r.Context()).ID, chi.URLParam(r, "runID")); err != nil {
		httpx.WriteProblem(w, r, a.runErr(err))
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

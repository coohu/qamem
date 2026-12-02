package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"qamem/internal/model"
	"qamem/internal/service"
)

type API struct {
	svc   *service.Service
	token string
}

func New(svc *service.Service, token string) *API {
	return &API{svc: svc, token: token}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/messages", a.ingest)
	mux.HandleFunc("POST /v1/messages/batch", a.batch)
	mux.HandleFunc("POST /v1/timeline", a.timeline)
	mux.HandleFunc("GET /v1/turns", a.turns)
	return a.auth(mux)
}

func (a *API) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.token != "" && r.URL.Path != "/healthz" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(a.token)) != 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type ingestReq struct {
	model.Message
	Retrieve *service.TimelineRequest `json:"retrieve"`
}

type ingestResp struct {
	service.IngestResult
	Timeline *service.TimelineResponse `json:"timeline,omitempty"`
}

func (a *API) ingest(w http.ResponseWriter, r *http.Request) {
	var req ingestReq
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	var tl *service.TimelineResponse
	var wg sync.WaitGroup
	if req.Retrieve != nil {
		tr := *req.Retrieve
		tr.UserID = req.UserID
		if tr.Query == "" {
			tr.Query = req.Content
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			tl, _ = a.svc.Timeline(ctx, tr)
		}()
	}
	res, err := a.svc.Ingest(ctx, req.Message)
	wg.Wait()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ingestResp{IngestResult: res, Timeline: tl})
}

func (a *API) batch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID   string          `json:"user_id"`
		Messages []model.Message `json:"messages"`
	}
	if !decode(w, r, &req) {
		return
	}
	res, err := a.svc.Import(r.Context(), req.UserID, req.Messages)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) timeline(w http.ResponseWriter, r *http.Request) {
	var req service.TimelineRequest
	if !decode(w, r, &req) {
		return
	}
	res, err := a.svc.Timeline(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *API) turns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var from, to time.Time
	var err error
	if v := q.Get("from"); v != "" {
		if from, err = time.Parse(time.RFC3339, v); err != nil {
			writeErr(w, service.InvalidError("from must be RFC3339"))
			return
		}
	}
	if v := q.Get("to"); v != "" {
		if to, err = time.Parse(time.RFC3339, v); err != nil {
			writeErr(w, service.InvalidError("to must be RFC3339"))
			return
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	turns, err := a.svc.Turns(r.Context(), q.Get("user_id"), from, to, q.Get("session_id"), limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	if turns == nil {
		turns = []*model.Turn{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"turns": turns})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json: " + err.Error()})
		return false
	}
	return true
}

func writeErr(w http.ResponseWriter, err error) {
	var inv service.InvalidError
	if errors.As(err, &inv) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": inv.Error()})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

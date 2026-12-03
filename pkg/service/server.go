package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/intentd/once/pkg/claim"
)

// Server serves the API.
type Server struct {
	Store *claim.Store
	Auth  TokenReview
	// TTL is the store's: the server tells a runner to renew at a third of it.
	TTL time.Duration
	// Addr is where Serve listens, as Address makes it.
	Addr string
	// MaxWait caps how long a GET with wait= blocks.
	MaxWait time.Duration
	// Poll is how often a waiting GET reads the claim again.
	Poll time.Duration
	// Namespaces, when set, are the only namespaces once serves: a caller
	// from any other is refused (403).
	Namespaces []string
	// Versions works out a version from the caller's pod, when a request
	// gives none. Nil: a version is required.
	Versions *claim.PodVersions
}

// Handler is the API's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /v1/claims/{name}", s.withCaller(s.claim))
	mux.HandleFunc("GET /v1/claims/{name}", s.withCaller(s.get))
	mux.HandleFunc("POST /v1/claims/{name}/renew", s.withCaller(s.holder(s.Store.Renew)))
	mux.HandleFunc("POST /v1/claims/{name}/done", s.withCaller(s.holder(s.Store.Done)))
	mux.HandleFunc("POST /v1/claims/{name}/fail", s.withCaller(s.holder(s.Store.Fail)))
	return mux
}

// handler is a route that knows its caller.
type handler func(w http.ResponseWriter, r *http.Request, c Caller)

// withCaller authenticates the request's bearer token, then runs h.
func (s *Server) withCaller(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		c, err := s.Auth.Authenticate(r.Context(), token)
		if err != nil {
			status := http.StatusUnauthorized
			if !errors.Is(err, ErrUnauthenticated) {
				status = http.StatusBadGateway // Kubernetes couldn't be asked
			}
			writeError(w, status, err)
			return
		}
		if len(s.Namespaces) > 0 && !slices.Contains(s.Namespaces, c.Namespace) {
			writeError(w, http.StatusForbidden, fmt.Errorf("once doesn't serve namespace %s: it serves %s", c.Namespace, strings.Join(s.Namespaces, ", ")))
			return
		}
		h(w, r, c)
	}
}

// claim is POST /v1/claims/{name}?version=: 201 for the one that runs it,
// 200 when it is done, 202 while someone else runs it.
func (s *Server) claim(w http.ResponseWriter, r *http.Request, c Caller) {
	key, ok := s.keyOf(w, r, c)
	if !ok {
		return
	}
	holder := c.Pod
	if holder == "" {
		holder = r.URL.Query().Get("holder")
	}
	if holder == "" {
		writeError(w, http.StatusBadRequest, errors.New("holder: the token names no pod; pass ?holder= (the pod's name)"))
		return
	}
	var limit *int // none: no limit
	if v := r.URL.Query().Get("backoffLimit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, errors.New("backoffLimit: a number, 0 or more"))
			return
		}
		limit = &n
	}
	res, err := s.Store.Claim(r.Context(), claim.Claimant{Key: key, Holder: holder, BackoffLimit: limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := res
	status := http.StatusAccepted
	switch {
	case res.Run:
		status = http.StatusCreated
	case res.State == claim.Done:
		status = http.StatusOK
	}
	writeJSON(w, status, out)
}

// get is GET /v1/claims/{name}?version=[&wait=]: where the work stands;
// with wait, it blocks until the work is no longer running (done, failed,
// or its holder gone) or the wait ends.
func (s *Server) get(w http.ResponseWriter, r *http.Request, c Caller) {
	key, ok := s.keyOf(w, r, c)
	if !ok {
		return
	}
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			writeError(w, http.StatusBadRequest, errors.New("wait: a duration, like 60s"))
			return
		}
		wait = min(d, s.MaxWait)
	}
	ctx, cancel := context.WithTimeout(r.Context(), wait)
	defer cancel()
	for {
		res, err := s.Store.Get(r.Context(), key)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if res.State != claim.Running || wait == 0 {
			writeJSON(w, http.StatusOK, res)
			return
		}
		select {
		case <-ctx.Done():
			writeJSON(w, http.StatusOK, res)
			return
		case <-time.After(s.Poll):
		}
	}
}

// HolderRequest is the body of renew, done and fail.
type HolderRequest struct {
	Version string `json:"version"`
	Token   string `json:"token"`
}

// holder is renew, done or fail: the holder's ticket, then act.
func (s *Server) holder(act func(context.Context, claim.Ticket) error) handler {
	return func(w http.ResponseWriter, r *http.Request, c Caller) {
		var req HolderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Version == "" || req.Token == "" {
			writeError(w, http.StatusBadRequest, errors.New(`body: {"version": "…", "token": "…"}`))
			return
		}
		key := claim.Key{Namespace: c.Namespace, Name: r.PathValue("name"), Version: req.Version}
		err := act(r.Context(), claim.Ticket{Key: key, Token: req.Token})
		switch {
		case errors.Is(err, claim.ErrNotHolder):
			writeError(w, http.StatusConflict, err)
		case err != nil:
			writeError(w, http.StatusInternalServerError, err)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// keyOf is the claim's key: the caller's namespace, the path's name, and
// the query's version, or one worked out from the caller's pod.
func (s *Server) keyOf(w http.ResponseWriter, r *http.Request, c Caller) (claim.Key, bool) {
	version := r.URL.Query().Get("version")
	if version == "" {
		if s.Versions == nil || c.Pod == "" {
			writeError(w, http.StatusBadRequest, errors.New("version: required, as ?version=v42 (the token names no pod to read it from)"))
			return claim.Key{}, false
		}
		v, err := s.Versions.Of(r.Context(), c.Namespace, c.Pod)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return claim.Key{}, false
		}
		version = v
	}
	return claim.Key{Namespace: c.Namespace, Name: r.PathValue("name"), Version: version}, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

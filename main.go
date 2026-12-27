// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

// Command button is a self-hostable replacement for AWS IoT 1-Click:
// "buttons" with secret press URLs that fire webhooks.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	serviceName = "button"
	version     = "0.1.0"
)

func main() {
	dataDir := envOr("KEPT_DATA", "./data")
	st, err := OpenStore(dataDir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	srv := &Server{
		Store:     st,
		APIKey:    os.Getenv("KEPT_API_KEY"),
		PublicURL: strings.TrimRight(os.Getenv("KEPT_PUBLIC_URL"), "/"),
		Client:    &http.Client{Timeout: 5 * time.Second},
	}
	addr := ":" + envOr("PORT", "8085")
	log.Printf("%s %s listening on %s (data %s)", serviceName, version, addr, dataDir)
	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(hs.ListenAndServe())
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Server holds the HTTP handlers and their dependencies.
type Server struct {
	Store     *Store
	APIKey    string
	PublicURL string // optional base used to build absolute press URLs
	Client    *http.Client
}

// Handler returns the routed, auth-wrapped handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": serviceName, "version": version})
	})
	mux.HandleFunc("POST /buttons", s.createButton)
	mux.HandleFunc("GET /buttons", s.listButtons)
	mux.HandleFunc("GET /buttons/{id}", s.getButton)
	mux.HandleFunc("PUT /buttons/{id}", s.updateButton)
	mux.HandleFunc("DELETE /buttons/{id}", s.deleteButton)
	mux.HandleFunc("POST /buttons/{id}/rotate", s.rotateToken)
	mux.HandleFunc("GET /buttons/{id}/presses", s.listPresses)
	mux.HandleFunc("GET /press/{token}", s.press)
	mux.HandleFunc("POST /press/{token}", s.press)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not found")
	})
	return s.auth(mux)
}

// auth enforces KEPT_API_KEY on every route except /healthz and the
// press URLs, whose secret token is itself the credential (a physical
// button or a phone shortcut cannot send an Authorization header).
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.APIKey == "" || r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/press/") {
			next.ServeHTTP(w, r)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.APIKey)) != 1 {
			writeErr(w, http.StatusUnauthorized, "missing or invalid API key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type buttonInput struct {
	Name     *string   `json:"name"`
	Webhooks *[]string `json:"webhooks"`
}

func (in buttonInput) validate() error {
	if in.Webhooks != nil {
		for _, u := range *in.Webhooks {
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				return errors.New("webhook URLs must start with http:// or https://")
			}
		}
	}
	return nil
}

// buttonView adds the press URL to a stored button.
type buttonView struct {
	Button
	PressURL string `json:"press_url"`
}

func (s *Server) view(r *http.Request, b Button) buttonView {
	base := s.PublicURL
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return buttonView{Button: b, PressURL: base + "/press/" + b.Token}
}

func (s *Server) createButton(w http.ResponseWriter, r *http.Request) {
	var in buttonInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := in.validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hooks := []string{}
	if in.Webhooks != nil {
		hooks = *in.Webhooks
	}
	b, err := s.Store.CreateButton(strings.TrimSpace(*in.Name), hooks)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.view(r, b))
}

func (s *Server) listButtons(w http.ResponseWriter, r *http.Request) {
	out := []buttonView{}
	for _, b := range s.Store.Buttons() {
		out = append(out, s.view(r, b))
	}
	writeJSON(w, http.StatusOK, map[string]any{"buttons": out})
}

func (s *Server) getButton(w http.ResponseWriter, r *http.Request) {
	b, ok := s.Store.Button(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "button not found")
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, b))
}

func (s *Server) updateButton(w http.ResponseWriter, r *http.Request) {
	var in buttonInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := in.validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name cannot be empty")
		return
	}
	b, err := s.Store.UpdateButton(r.PathValue("id"), func(b *Button) {
		if in.Name != nil {
			b.Name = strings.TrimSpace(*in.Name)
		}
		if in.Webhooks != nil {
			b.Webhooks = *in.Webhooks
		}
	})
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "button not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, b))
}

func (s *Server) deleteButton(w http.ResponseWriter, r *http.Request) {
	err := s.Store.DeleteButton(r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "button not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) rotateToken(w http.ResponseWriter, r *http.Request) {
	b, err := s.Store.UpdateButton(r.PathValue("id"), func(b *Button) { b.Token = newToken() })
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "button not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, b))
}

func (s *Server) listPresses(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.Store.Button(r.PathValue("id")); !ok {
		writeErr(w, http.StatusNotFound, "button not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"presses": s.Store.Presses(r.PathValue("id"))})
}

var clickTypes = map[string]string{
	"single": "SINGLE", "double": "DOUBLE", "long": "LONG",
}

func (s *Server) press(w http.ResponseWriter, r *http.Request) {
	b, ok := s.Store.ButtonByToken(r.PathValue("token"))
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown press token")
		return
	}
	kind := strings.ToLower(r.URL.Query().Get("type"))
	if kind == "" && r.Method == http.MethodPost && r.ContentLength != 0 {
		var body struct {
			Type string `json:"type"`
		}
		if err := decode(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		kind = strings.ToLower(body.Type)
	}
	if kind == "" {
		kind = "single"
	}
	click, ok := clickTypes[kind]
	if !ok {
		writeErr(w, http.StatusBadRequest, "type must be single, double or long")
		return
	}
	p := Press{ID: newID(), ButtonID: b.ID, ClickType: click, At: time.Now().UTC()}
	p.Deliveries = fire(r.Context(), s.Client, b, p)
	if err := s.Store.AddPress(p); errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "unknown press token")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	p.Deliveries = redacted(p.Deliveries)
	writeJSON(w, http.StatusOK, p)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

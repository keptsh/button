// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func newTestServer(t *testing.T, apiKey string) (*Server, *httptest.Server) {
	t.Helper()
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, APIKey: apiKey, Client: http.DefaultClient}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func do(t *testing.T, method, url, key string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, r)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	raw, _ := io.ReadAll(resp.Body)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("non-JSON response %q: %v", raw, err)
		}
	}
	return resp, out
}

func TestHealthz(t *testing.T) {
	_, ts := newTestServer(t, "secret")
	resp, body := do(t, "GET", ts.URL+"/healthz", "", nil)
	if resp.StatusCode != 200 || body["ok"] != true || body["service"] != "button" || body["version"] != "0.1.0" {
		t.Fatalf("healthz = %d %v", resp.StatusCode, body)
	}
}

func TestAuthRequired(t *testing.T) {
	_, ts := newTestServer(t, "secret")
	resp, body := do(t, "GET", ts.URL+"/buttons", "", nil)
	if resp.StatusCode != 401 || body["error"] == nil {
		t.Fatalf("no key: %d %v", resp.StatusCode, body)
	}
	resp, _ = do(t, "GET", ts.URL+"/buttons", "wrong", nil)
	if resp.StatusCode != 401 {
		t.Fatalf("wrong key: %d", resp.StatusCode)
	}
	resp, _ = do(t, "GET", ts.URL+"/buttons", "secret", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("right key: %d", resp.StatusCode)
	}
}

type hookRecorder struct {
	mu   sync.Mutex
	got  []payload
	code int
}

func (h *hookRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var p payload
	_ = json.NewDecoder(r.Body).Decode(&p)
	h.mu.Lock()
	h.got = append(h.got, p)
	h.mu.Unlock()
	if h.code != 0 {
		w.WriteHeader(h.code)
	}
}

func TestPressFiresWebhooksAndRecordsHistory(t *testing.T) {
	_, ts := newTestServer(t, "k")
	okHook := &hookRecorder{}
	badHook := &hookRecorder{code: 500}
	ok := httptest.NewServer(okHook)
	defer ok.Close()
	bad := httptest.NewServer(badHook)
	defer bad.Close()

	resp, b := do(t, "POST", ts.URL+"/buttons", "k", map[string]any{"name": "Doorbell", "webhooks": []string{ok.URL, bad.URL}})
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %v", resp.StatusCode, b)
	}
	id := b["id"].(string)
	token := b["token"].(string)
	if !strings.HasSuffix(b["press_url"].(string), "/press/"+token) {
		t.Fatalf("press_url = %v", b["press_url"])
	}

	// Press URL works without the API key (the token is the secret).
	resp, p := do(t, "GET", ts.URL+"/press/"+token+"?type=double", "", nil)
	if resp.StatusCode != 200 || p["click_type"] != "DOUBLE" {
		t.Fatalf("press: %d %v", resp.StatusCode, p)
	}
	ds := p["deliveries"].([]any)
	if len(ds) != 2 || ds[0].(map[string]any)["status"] != float64(200) || ds[1].(map[string]any)["status"] != float64(500) {
		t.Fatalf("deliveries = %v", ds)
	}
	if len(okHook.got) != 1 || okHook.got[0].ClickType != "DOUBLE" || okHook.got[0].Button != "Doorbell" || okHook.got[0].Content == "" || okHook.got[0].Text == "" {
		t.Fatalf("hook got %+v", okHook.got)
	}

	// POST with JSON body type, and default single.
	resp, p = do(t, "POST", ts.URL+"/press/"+token, "", map[string]string{"type": "long"})
	if resp.StatusCode != 200 || p["click_type"] != "LONG" {
		t.Fatalf("post press: %d %v", resp.StatusCode, p)
	}
	resp, p = do(t, "POST", ts.URL+"/press/"+token, "", nil)
	if resp.StatusCode != 200 || p["click_type"] != "SINGLE" {
		t.Fatalf("default press: %d %v", resp.StatusCode, p)
	}
	resp, _ = do(t, "GET", ts.URL+"/press/"+token+"?type=triple", "", nil)
	if resp.StatusCode != 400 {
		t.Fatalf("bad type: %d", resp.StatusCode)
	}
	resp, _ = do(t, "GET", ts.URL+"/press/nope", "", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("bad token: %d", resp.StatusCode)
	}

	resp, h := do(t, "GET", ts.URL+"/buttons/"+id+"/presses", "k", nil)
	list := h["presses"].([]any)
	if resp.StatusCode != 200 || len(list) != 3 || list[0].(map[string]any)["click_type"] != "SINGLE" {
		t.Fatalf("history (newest first): %d %v", resp.StatusCode, h)
	}
}

func TestCRUDRotateAndPersistence(t *testing.T) {
	s, ts := newTestServer(t, "")
	resp, _ := do(t, "POST", ts.URL+"/buttons", "", map[string]any{"webhooks": []string{}})
	if resp.StatusCode != 400 {
		t.Fatalf("missing name: %d", resp.StatusCode)
	}
	resp, _ = do(t, "POST", ts.URL+"/buttons", "", map[string]any{"name": "x", "webhooks": []string{"ftp://nope"}})
	if resp.StatusCode != 400 {
		t.Fatalf("bad webhook: %d", resp.StatusCode)
	}
	_, b := do(t, "POST", ts.URL+"/buttons", "", map[string]any{"name": "Lamp"})
	id, oldTok := b["id"].(string), b["token"].(string)

	resp, b = do(t, "PUT", ts.URL+"/buttons/"+id, "", map[string]any{"name": "Desk lamp"})
	if resp.StatusCode != 200 || b["name"] != "Desk lamp" {
		t.Fatalf("update: %d %v", resp.StatusCode, b)
	}
	_, b = do(t, "POST", ts.URL+"/buttons/"+id+"/rotate", "", nil)
	newTok := b["token"].(string)
	if newTok == oldTok {
		t.Fatal("token not rotated")
	}
	if resp, _ := do(t, "GET", ts.URL+"/press/"+oldTok, "", nil); resp.StatusCode != 404 {
		t.Fatalf("old token still works: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", ts.URL+"/press/"+newTok, "", nil); resp.StatusCode != 200 {
		t.Fatalf("new token: %d", resp.StatusCode)
	}

	// Reopen the store from disk.
	st2, err := OpenStore(dirOf(s.Store))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := st2.Button(id); !ok || got.Name != "Desk lamp" || len(st2.Presses(id)) != 1 {
		t.Fatalf("persisted = %+v %v presses=%d", got, ok, len(st2.Presses(id)))
	}

	_, l := do(t, "GET", ts.URL+"/buttons", "", nil)
	if n := len(l["buttons"].([]any)); n != 1 {
		t.Fatalf("list len %d", n)
	}
	if resp, _ := do(t, "DELETE", ts.URL+"/buttons/"+id, "", nil); resp.StatusCode != 204 {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", ts.URL+"/buttons/"+id, "", nil); resp.StatusCode != 404 {
		t.Fatalf("get deleted: %d", resp.StatusCode)
	}
}

func dirOf(st *Store) string { return st.path[:strings.LastIndex(st.path, "/")] }

// The press link is given to other people, so its response must not show them
// the webhook URLs: a Discord or Slack webhook URL is itself a secret.
func TestPressResponseHidesWebhookURLs(t *testing.T) {
	_, ts := newTestServer(t, "k")
	ok := httptest.NewServer(&hookRecorder{})
	defer ok.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	_, b := do(t, "POST", ts.URL+"/buttons", "k", map[string]any{"name": "Bell",
		"webhooks": []string{ok.URL + "/hooks/s3cret", dead.URL + "/hooks/s3cret"}})
	_, p := do(t, "POST", ts.URL+"/press/"+b["token"].(string), "", nil)
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "s3cret") {
		t.Fatalf("press response leaks a webhook URL: %s", raw)
	}
	ds := p["deliveries"].([]any)
	if len(ds) != 2 || ds[0].(map[string]any)["status"] != float64(200) || ds[1].(map[string]any)["error"] == nil {
		t.Fatalf("deliveries = %v", ds)
	}
	// The owner still sees everything in the history.
	_, h := do(t, "GET", ts.URL+"/buttons/"+b["id"].(string)+"/presses", "k", nil)
	raw, _ = json.Marshal(h)
	if !strings.Contains(string(raw), "s3cret") {
		t.Fatalf("history lost the webhook URL: %s", raw)
	}
}

// A small device may hang up as soon as it has sent the request.
func TestWebhooksFireWhenTheCallerHangsUp(t *testing.T) {
	got := make(chan struct{}, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got <- struct{}{} }))
	defer hook.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := fire(ctx, http.DefaultClient, Button{Webhooks: []string{hook.URL}}, Press{})
	select {
	case <-got:
	default:
		t.Fatalf("webhook was not called: %+v", out)
	}
}

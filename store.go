// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// maxPressesPerButton caps the stored history per button (oldest dropped).
const maxPressesPerButton = 500

var errNotFound = errors.New("not found")

// Button is a virtual IoT button.
type Button struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Token     string    `json:"token"`
	Webhooks  []string  `json:"webhooks"`
	CreatedAt time.Time `json:"created_at"`
}

// Delivery is the outcome of one webhook call for a press.
type Delivery struct {
	URL    string `json:"url,omitempty"`
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Press is one recorded click.
type Press struct {
	ID         string     `json:"id"`
	ButtonID   string     `json:"button_id"`
	ClickType  string     `json:"click_type"`
	At         time.Time  `json:"at"`
	Deliveries []Delivery `json:"deliveries"`
}

type state struct {
	Buttons map[string]Button  `json:"buttons"`
	Presses map[string][]Press `json:"presses"`
}

// Store keeps all state in memory and persists it to one JSON file.
type Store struct {
	mu   sync.Mutex
	path string
	s    state
}

// OpenStore loads (or creates) dir/button.json.
func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	st := &Store{path: filepath.Join(dir, "button.json"), s: state{Buttons: map[string]Button{}, Presses: map[string][]Press{}}}
	b, err := os.ReadFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &st.s); err != nil {
		return nil, err
	}
	if st.s.Buttons == nil {
		st.s.Buttons = map[string]Button{}
	}
	if st.s.Presses == nil {
		st.s.Presses = map[string][]Press{}
	}
	return st, nil
}

// save writes atomically; caller holds mu.
func (st *Store) save() error {
	b, err := json.MarshalIndent(st.s, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, st.path)
}

func (st *Store) CreateButton(name string, hooks []string) (Button, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	b := Button{ID: newID(), Name: name, Token: newToken(), Webhooks: hooks, CreatedAt: time.Now().UTC()}
	st.s.Buttons[b.ID] = b
	return b, st.save()
}

func (st *Store) Buttons() []Button {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Button, 0, len(st.s.Buttons))
	for _, b := range st.s.Buttons {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (st *Store) Button(id string) (Button, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	b, ok := st.s.Buttons[id]
	return b, ok
}

func (st *Store) ButtonByToken(token string) (Button, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, b := range st.s.Buttons {
		if token != "" && b.Token == token {
			return b, true
		}
	}
	return Button{}, false
}

func (st *Store) UpdateButton(id string, fn func(*Button)) (Button, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	b, ok := st.s.Buttons[id]
	if !ok {
		return Button{}, errNotFound
	}
	fn(&b)
	st.s.Buttons[id] = b
	return b, st.save()
}

func (st *Store) DeleteButton(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.s.Buttons[id]; !ok {
		return errNotFound
	}
	delete(st.s.Buttons, id)
	delete(st.s.Presses, id)
	return st.save()
}

func (st *Store) AddPress(p Press) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.s.Buttons[p.ButtonID]; !ok {
		return errNotFound // button deleted mid-press
	}
	list := append(st.s.Presses[p.ButtonID], p)
	if len(list) > maxPressesPerButton {
		list = list[len(list)-maxPressesPerButton:]
	}
	st.s.Presses[p.ButtonID] = list
	return st.save()
}

// Presses returns a button's history, newest first.
func (st *Store) Presses(buttonID string) []Press {
	st.mu.Lock()
	defer st.mu.Unlock()
	src := st.s.Presses[buttonID]
	out := make([]Press, len(src))
	for i, p := range src {
		out[len(src)-1-i] = p
	}
	return out
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func newID() string    { return randHex(8) }
func newToken() string { return randHex(24) }

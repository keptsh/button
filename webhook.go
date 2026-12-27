// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
)

// payload is sent to every webhook. "content" makes it a valid Discord
// webhook body and "text" a valid Slack one; the rest is for custom
// receivers.
type payload struct {
	Content   string `json:"content"`
	Text      string `json:"text"`
	Event     string `json:"event"`
	ButtonID  string `json:"button_id"`
	Button    string `json:"button"`
	ClickType string `json:"click_type"`
	PressID   string `json:"press_id"`
	At        string `json:"at"`
}

// fire POSTs the press to each webhook in parallel and reports results
// in the same order as b.Webhooks.
func fire(ctx context.Context, c *http.Client, b Button, p Press) []Delivery {
	msg := fmt.Sprintf("Button %q: %s click", b.Name, p.ClickType)
	body, _ := json.Marshal(payload{
		Content: msg, Text: msg, Event: "press",
		ButtonID: b.ID, Button: b.Name, ClickType: p.ClickType,
		PressID: p.ID, At: p.At.Format("2006-01-02T15:04:05Z07:00"),
	})
	ctx = context.WithoutCancel(ctx) // deliver even if the caller has hung up
	out := make([]Delivery, len(b.Webhooks))
	var wg sync.WaitGroup
	for i, url := range b.Webhooks {
		wg.Add(1)
		go func(i int, url string) {
			defer wg.Done()
			d := Delivery{URL: url}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
			if err != nil {
				d.Error = err.Error()
				out[i] = d
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "kept-button/"+version)
			resp, err := c.Do(req)
			if err != nil {
				d.Error = err.Error()
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				resp.Body.Close()
				d.Status = resp.StatusCode
				if resp.StatusCode >= 300 {
					d.Error = "webhook returned " + resp.Status
				}
			}
			out[i] = d
		}(i, url)
	}
	wg.Wait()
	return out
}

// redacted is what the holder of a press link may see of the deliveries: how
// each one went, but not where it went. Webhook URLs are often secrets.
func redacted(ds []Delivery) []Delivery {
	out := make([]Delivery, len(ds))
	for i, d := range ds {
		out[i].Status = d.Status
		if d.Error != "" {
			out[i].Error = "delivery failed"
		}
	}
	return out
}

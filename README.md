# kept/button

Virtual IoT buttons: every button gets a secret URL, and pressing it fires your webhooks.

**Replaces: AWS IoT 1-Click (retired Jan 29, 2025)**

Part of [kept](https://github.com/keptsh) — open source that doesn't get shut down.

## Quick start

Docker:

```sh
docker build -t kept-button .
docker run -p 8085:8085 -v kept-button:/data -e KEPT_API_KEY=change-me kept-button
```

Go (1.22+):

```sh
KEPT_API_KEY=change-me go run .
```

Create a button and press it:

```sh
curl -s -X POST localhost:8085/buttons \
  -H 'Authorization: Bearer change-me' -H 'Content-Type: application/json' \
  -d '{"name":"Doorbell","webhooks":["https://discord.com/api/webhooks/..."]}'
# => {"id":"…","token":"…","press_url":"http://localhost:8085/press/<token>", …}

curl "localhost:8085/press/<token>?type=double"
```

Each webhook receives a JSON POST that Discord (`content`) and Slack (`text`)
accept as-is, plus structured fields:

```json
{"content":"Button \"Doorbell\": DOUBLE click","text":"…","event":"press",
 "button_id":"…","button":"Doorbell","click_type":"DOUBLE","press_id":"…","at":"2026-01-01T00:00:00Z"}
```

## API

| Method | Path | Description |
|---|---|---|
| GET | `/healthz` | `{"ok":true,"service":"button","version":"0.1.0"}` (no auth) |
| POST | `/buttons` | Create: `{"name":"…","webhooks":["https://…"]}` → 201 with `token` and `press_url` |
| GET | `/buttons` | List buttons |
| GET | `/buttons/{id}` | Get one button |
| PUT | `/buttons/{id}` | Update `name` and/or `webhooks` |
| DELETE | `/buttons/{id}` | Delete a button and its history → 204 |
| POST | `/buttons/{id}/rotate` | Issue a new secret token (old press URL stops working) |
| GET | `/buttons/{id}/presses` | Press history, newest first (last 500 kept), with each webhook's result |
| GET / POST | `/press/{token}` | Press the button. Click type from `?type=single\|double\|long` or a POST body `{"type":"long"}`; default `single`. No API key needed: the token is the secret. |

Webhooks are called in parallel with a 5 s timeout; the press response lists
each delivery's HTTP status or that it failed. It leaves out the webhook URLs, because
anyone with the press link can see it; the press history has the full details. Errors are returned as `{"error":"message"}`.

## Configuration

| Env | Default | Description |
|---|---|---|
| `PORT` | `8085` | Listen port |
| `KEPT_DATA` | `./data` | Data directory (state is kept in `button.json`) |
| `KEPT_API_KEY` | — | If set, every route except `/healthz` and `/press/{token}` requires `Authorization: Bearer <key>` |
| `KEPT_PUBLIC_URL` | request host | Base URL used to build `press_url`, e.g. `https://button.example.com` |

## Licence

AGPL-3.0-or-later. See [LICENSE](LICENSE).

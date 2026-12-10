# Night Watch

A real-time fraud rule engine for Byte City Bank (RUET CSE Fest 2K27, Byte City Mission 01).

**Team:** Accio Tesseram

**Live:** https://night-watch-production-7238ec73.up.railway.app (`GET /health`, `POST /decide`)

**Video and submission files:** https://drive.google.com/drive/folders/1Q4Ow83WvuLG_ha0kvLHhnk3dWfCF_jXm?usp=drive_link

## Run

```bash
go run ./cmd/server                      # listens on 0.0.0.0:$PORT (default 8080)
go test -race ./...                      # offline test nights; Night 0 replay runs when GEMINI_API_KEY is set
go run ./cmd/replay http://localhost:8080 spec/Night_Watch_Night_0.json
```

Environment variables:

| Variable | Purpose |
|---|---|
| `GEMINI_API_KEY`, `GEMINI_API_KEY_2` | Gemini keys, rotated when one hits a quota limit. Only the rule compiler uses them. |
| `GEMINI_MODEL` | Optional comma-separated list of models to override the default list. |
| `PORT` | HTTP port. |

## Deploy

Railway, deployed from a clean `git archive` of the commit with the Railway CLI:

```bash
git archive HEAD | tar -x -C ../nw-deploy && cd ../nw-deploy && railway up --detach --service night-watch
```

Single replica, all state in memory. The keys are set only as Railway variables.

## Design

```
POST /decide
  -> validate (400 MALFORMED_JSON / MISSING_FIELD / INVALID_FIELD / UNKNOWN_TYPE)
  -> session lookup (400 UNKNOWN_SESSION), account check (400 UNKNOWN_ACCOUNT)
  -> session goroutine (one per night, owns all of its state)
       sequencer: duplicates (stored answer / 409 PAYLOAD_MISMATCH), parking, gap timer, 409 STALE_SEQ
       processor, strict seq order:
         rules events -> compiled ruleset swapped in
         verdicts     -> release / capture holds, mark fraud payees
         money in     -> credit
         money out    -> frozen? -> funds? -> rules -> hold capacity -> freeze -> apply
```

- **Concurrency.** Each night has one goroutine, and requests reach it over a channel, so there are no cross-session locks and no double spend. `go test -race` passes, including a 30-request burst on one account.
- **Ledger.** Available balance = opening + credits - approved debits - open holds.
- **Features** (`internal/features`). One generic function is driven by a table with one row per keyword of the Rule Language keyword table: event types, key, window, filter, aggregate (count / sum / max / distinct / latest / minutes since), and whether the current event counts. Built-in facts are computed separately.
- **Rule compiler** (`internal/rules`). This is a hybrid:
  - The outcome (decision, reason, freeze, stop) is read deterministically from the fixed outcome words of Rule Language §1.7.
  - The condition tree comes from Gemini (temperature 0, JSON output). The prompt is the convention list plus the Rule Language text and keyword table. This runs only at compile time.
  - A deterministic verifier checks the tree against the text: every number and quoted string in the text must be used, and every fact must be a table keyword (anything else reads as missing). On a mismatch the model is asked once more with the problems listed.
  - Results are cached by sha256 of the text. Concurrent identical compiles are de-duplicated.
  - Models and keys are raced with failover: a 429 or 503 moves to the next model or key at once, and a slow answer starts a second request after 4.2 s.
  - A compile that misses the deadline keeps running in the background and patches the live ruleset when it finishes.
- **Evaluation** is plain Go and deterministic. Missing values, nulls and type mismatches make a leaf false (only `is_missing` is true on them). `contains_any` applies NFC normalisation and lower-casing to both sides.
- Ambiguous spec points are listed in [ASSUMPTIONS.md](ASSUMPTIONS.md).

## Layout

| Path | What |
|---|---|
| `cmd/server` | HTTP server |
| `cmd/replay` | Replays a night file against a base URL and diffs status and body field by field |
| `cmd/compilecheck` | Compiles rulesets or test rule texts and prints the trees (dev tool) |
| `internal/validate` | Request validation (all 400 codes) |
| `internal/engine` | Sessions, sequencer, ledger, decision pipeline, verdicts, freeze, capacity |
| `internal/features` | Built-in facts and the feature table |
| `internal/rules` | Condition tree, evaluator, compiler, verifier, cache |
| `internal/llm` | Gemini REST client (compile time only) |
| `testdata/` | Adversarial rule texts with expected trees |

## Tech stack

Go 1.22+, standard library `net/http`, and one library: `golang.org/x/text` (Unicode NFC). Hosted on Railway (Docker, distroless static image).

## AI tools used

- **Claude Code** (Anthropic) wrote most of the code, working from our build plan.
- **Google Antigravity (agy)** drafted adversarial rule texts and test inputs. Every expected tree was checked against the spec by hand.
- **Google Gemini API** (`gemini-3.5-flash`, with `gemini-flash-latest` and `gemini-3.5-flash-lite` / `gemini-3.1-flash-lite` as fallbacks) translates spoken rule conditions into condition trees at compile time. Money decisions never call an AI.

## Credits

- `golang.org/x/text` (BSD-3-Clause)
- Google Gemini API
- Railway (hosting)
- Docker images: `golang:1.23-alpine`, `gcr.io/distroless/static-debian12`

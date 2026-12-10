NIGHT WATCH BUILD PLAN (Go, sprint mode) v3
Merged: friend's plan v2 + Nash's setup prompt. This file is the plan of record. Read it once, then work from it.

Window: 10 Dec, 6:00 to 10:00 PM Dhaka. Code freeze 9:30 PM. Submit by 9:50 PM.
Deliverables: HTTPS base URL (GET /health, POST /decide), GitHub repo + commit hash, explanation video (tie-break only).
Uptime: live and UNCHANGED until 14 Dec 10:00 PM (rulebook wins over the statement's 12 Dec). No commits, pushes or deploys after 10 PM.
Proof: no grader access. Night 0 replay + our own test nights are the only proof.
Source of truth: spec/Night_Watch_Problem_Statement.md and spec/Night_Watch_Rule_Language.md. If this plan disagrees with the spec, the spec wins; tell Nash.

Team: Nash (GitHub Mashrafi-Elahi) owns the repo. Teammate shamspahlowan joins later and takes internal/rules + internal/llm. Keep package boundaries clean.


0. DECISIONS (fixed)

1. Go 1.22+, net/http only, no framework. Single instance, all state in memory.
2. Deterministic everywhere. A correct service gives the same response for the same night, so ordering, ledger, facts, features and evaluation are plain Go. No AI on the request path for money events.
3. Rule compiler is hybrid, deterministic first:
   a. Deterministic layer (always runs): outcome from the fixed words of Rule Language 1.7 (approve / hold / decline, the reason phrases, "freeze the account", "don't check any further rules" / "keep checking the rest"); extract every number and every double-quoted string; boundary words to operators ("or more"/"at least" = gte, "more than" = gt, "or less"/"no more than" = lte, "less than" = lt).
   b. LLM layer (compile time only): Gemini API, GEMINI_API_KEY env, free tier, fastest Flash model, temperature 0, JSON output. Prompt = Rule Language 1.3 to 1.7 + full keyword table + the Night 0 worked example. Turns the condition into the JSON tree of Rule Language 1.1.
   c. Deterministic verifier: every fact is a table keyword (else "undefined.<name>", which reads as missing, correct for trap rules); numbers and quoted strings in the tree are exactly those in the text, nothing extra; outcome equals the deterministic layer (deterministic wins).
   d. Cache by sha256(text). Compile a ruleset's rules in parallel, 6 s total timeout, retry once, then 422 COMPILATION_FAILED.
   e. Phrase lexicon fallback for the common features (SIM swap, failed logins, outgoing payments, new payee, amount) when the LLM is down.
   f. Failed SESSION_START: night exists, no rules, default applies. Failed RULES_UPDATE: previous ruleset stays. 422 takes its seq's turn and is repeated for duplicates.
4. No fraud logic of our own. Rule Language 1.6 tip: extra checks make answers wrong. Undefined concepts read as missing; never compute them.
5. Hosting: Railway Trial (no sleep), deployed ONLY with the Railway CLI (railway up). Never connect GitHub auto-deploy. Single replica, Serverless OFF. Key in Railway variables only.


1. ARCHITECTURE

POST /decide
 -> decode JSON (400 MALFORMED_JSON)
 -> validate envelope + per-type fields (400 MISSING_FIELD / INVALID_FIELD / UNKNOWN_TYPE)
 -> session lookup (400 UNKNOWN_SESSION; SESSION_START creates it), 400 UNKNOWN_ACCOUNT
 -> Sequencer (per session):
      dup seq, same canonical payload (ignore received_at) -> stored response
      dup seq, different payload -> 409 PAYLOAD_MISMATCH
      seq given up -> 409 STALE_SEQ
      seq ahead -> park and wait; gap timer (gap_timeout_ms) starts when a later seq waits on a missing one, then gives the missing seq up
 -> Processor (one goroutine per session, strict seq order)
      non-money -> append to history, plain ACK (RULES_UPDATE -> compile -> swap ruleset)
      money -> pipeline steps 1-7
 -> response back to the waiting request. Every request answers within 8 s.

Concurrency: one goroutine per session owns its state; requests send over a channel and wait for the reply. No cross-session locks, no races, no double spend. go test -race must pass.

Packages: cmd/server, cmd/replay, internal/model, internal/validate, internal/sequencer, internal/ledger, internal/rules (compiler, verifier, evaluator), internal/features, internal/llm.

Details that cost marks:
- 400s change no state and don't take the seq's turn. Unknown extra fields are ignored. bool is never a number.
- Available balance = opening + credits - approved debits - open holds.
- Pipeline: 1 money in credited (even frozen), APPROVE NONE; 2 frozen -> DECLINE ACCOUNT_FROZEN; 3 funds -> DECLINE INSUFFICIENT_FUNDS; 4 rules; 5 HOLD over capacity -> APPROVE HOLD_CAPACITY_EXCEEDED (matched_rules unchanged); 6 freeze if final DECLINE and a matched DECLINE rule has freeze; 7 apply and store.
- Hold capacity per Dhaka clock hour of the event ts. Only final HOLDs use it. Never refunded.
- Verdicts act only on an open HOLD: FRAUD releases, LEGIT captures (and credits an INTERNAL receiver). FRAUD on any TRANSFER marks its payee confirmed_fraud for the rest of the night. Repeats do nothing.
- INTERNAL approve credits the receiver now; held ones only on LEGIT.
- Several matching non-stop rules: most severe decision wins (DECLINE > HOLD > APPROVE); reason_codes = matched reasons in evaluation order, de-duplicated, NONE dropped unless nothing else; default only when nothing matches. One function, flip fast if organisers say otherwise. Note in ASSUMPTIONS.md.
- Rules evaluated by priority ascending, ties by id codepoint order; disabled rules skipped.
- Leaves per Rule Language 1.4: missing, null or wrong type is false for every op except is_missing (neq and not_in too). contains_any: NFC + lowercase both sides.
- facts = every fact/feature read by any enabled rule of the live ruleset, computed even if that rule didn't match (Night 0 proves this), null if missing. Never echo event.* or undefined.*.
- Features: one generic Go function driven by a spec table (event types, key, window, filter, aggregate count/sum/max/distinct/latest/mins_since, include current, empty value 0 or missing). About 40 keywords in one map literal. Window ts in [t-W, t] inclusive, minutes floored, int64. Only computed for events that reach the rule engine.
- explanation string on every money event, like Night 0.


2. SETUP (first 15 min)

1. Check go, gh auth status, docker. Install golang via apt if missing.
2. gh repo create night-watch --private (owner Mashrafi-Elahi). Spec files into spec/. This file stays at root as BUILD_PLAN.md. .gitignore: .env, bin/. go mod init github.com/Mashrafi-Elahi/night-watch.
3. gh api -X PUT repos/Mashrafi-Elahi/night-watch/collaborators/shamspahlowan
4. GET /health {"status":"ok"}, POST /decide stub, listen on 0.0.0.0:$PORT (default 8080), multi-stage Dockerfile (static binary, ~15 MB). Commit, push.
5. Railway: install CLI (bash <(curl -fsSL cli.new), else npx @railway/cli), railway login (give Nash the URL), railway init --name night-watch, railway up --detach, railway variables --set GEMINI_API_KEY=<ask Nash, never write to a file>, railway domain. curl <url>/health. Tell Nash the URL.


3. BUILD ORDER (marks in brackets)

After each step: go test -race ./..., commit, push, railway up --detach.
1. internal/model: Event, Response, processor interface. The contract; changes need Nash's ok.
2. Validation, all 400 codes, sessions, isolation [Validation 7 + Isolation 6]
3. Sequencer: order, duplicates, gap, stale [Out-of-order 12 + Idempotency 9]
4. Ledger + pipeline + session goroutine [Ledger 10 + Concurrency 12]
5. Built-in facts + feature table [Facts & features 18, largest]
6. Compiler (deterministic layer + LLM + verifier + cache) + evaluator [Rule engine 14]
7. Verdicts, freeze, confirmed_fraud, capacity [Consequences 12]
8. cmd/replay: replays spec/Night_Watch_Night_0.json against a base URL (ooo waves concurrent in listed order, ~50 ms stagger), diffs status + body field by field. 7/7 exact locally and live.
9. Test nights: duplicates, dropped seq + late copy (STALE_SEQ), 30-request burst on one account, verdicts, capacity overflow, freeze, rule update reading older history, every 400 code, 10 paraphrased rule texts with known trees.
10. README: setup, run, deploy (Railway CLI), design, tech stack, AI tools used (Claude Code, Google Antigravity agy, Gemini API), libraries credited, live URL.


4. TIMELINE (Dhaka)

6:15-6:35  setup, /health live on Railway
6:35-7:20  model, validation, session goroutine, sequencer, idempotency, cmd/replay
7:20-8:00  ledger pipeline, holds, capacity, freeze, verdicts
8:00-8:50  feature table, built-ins, evaluator, compiler. 8:45 status to Nash. 8:50 Night 0 7/7.
8:50-9:20  test nights
9:20-9:30  final railway up, replay against live URL, print git rev-parse HEAD. CODE FREEZE 9:30.
9:30-9:45  video
9:45-9:50  submit (URL, repo, commit hash, video link)
Optional only if everything passes by 9:20: shadow anomaly score for the video, never touching decision, reason_codes, matched_rules or facts.


5. OFFLOAD TO AGY (save Claude tokens)

agy = Google Antigravity CLI, already installed and signed in on this machine. Use it for cheap grunt work; Claude stays on code and decisions.
Call: agy -p "<task>" --effort high --output-format text   (xhigh only for a hard question)
If it returns empty output from a non-TTY shell, try agy-run from agy-headless-bridge; if that's not available, skip agy and do it yourself, don't debug it.
Send agy: spec text, rule texts, test ideas, README/video drafts. Never send API keys, .env, or tokens.
agy hallucinates: its output is a draft or test input, never an answer. Verify against the spec before using.
Good agy jobs:
- 10 paraphrases of each Night 0 rule following Rule Language 1.7 (Claude checks each keeps the exact meaning and writes the expected tree).
- Extra adversarial test nights as JSON (Claude computes expected answers from the spec, not from agy).
- Second opinion on ambiguous spec points (multi-rule combination, duplicate payload compare).
- README first draft and the video script (Nash rewrites the script in his own Bangla-English).
- Turning the keyword table into a draft Go map literal (Claude checks every row against the spec).


6. PRE-MORTEM

1. Wrong rule translation (gte vs gt, nested either/or): deterministic boundary map + literal check in verifier + paraphrase tests.
2. Timeouts (compile + waiting on a lost event): LLM timeout 6 s, parallel per-rule compile, gap timer independent of compile, every wait under 8 s.
3. Host restart or sleep: Railway Trial (no sleep), single replica, cron-job.org pinging /health every 5 min until 14 Dec 10 PM.
4. Deploying late: skeleton live in the first 20 minutes.
5. Gemini free-tier limits during the 48 h evaluation: sha256 cache, lexicon fallback.


7. VIDEO (3-4 min, Nash's own voice, Bangla-English)

20 s problem: spoken rules, exact money, messy delivery.
60 s architecture: sequencer, session goroutine, ledger, hybrid compiler, feature table.
60 s live demo on the deployed URL: Night 0 replay passing; one rule said two ways compiling to the same tree; 30 parallel withdrawals leaving the balance right.
40 s why: AI only where text is messy, verified and cached; money is deterministic Go.
20 s limits and next steps.
Record with GNOME recorder (Ctrl+Alt+Shift+R) or OBS. Upload to Drive, "Anyone with the link".


8. SUBMISSION CHECKLIST

- Live HTTPS URL, /health returns {"status":"ok"}
- Night 0 replay 7/7 on the live URL
- Commit hash of the deployed version in the form
- README: run, deploy, design, AI tools, libraries
- API key only in Railway variables
- Video link viewable by anyone
- Uptime monitor on until 14 Dec 10 PM
- After 10 PM: repo public, then no commits, pushes or railway up


WORKING RULES FOR CLAUDE
Small conventional commits, pull --rebase before push, never commit keys. Ambiguous spec: take the literal reading, log it in ASSUMPTIONS.md, keep going. Short status lines, not essays. Don't re-read the spec files every step; open the exact section you need.

# The meal planner's backend in Go — design

Date: 2026-12-20 · Size: **large / critical** (go-migration skill)

## Why

The NAS has 1.75 GB RAM and swaps. In Go, the same work took 9–22 MiB for inventory, the hub and brightville,
compared with 58–100 MiB in Python. The meal planner is the fifth app to move. It is the biggest one so far: about
6k lines of Python and 6k lines of tests, with photos, recipe mails, AI calls, Bring and web scraping.

## Goals

- A **drop-in** Go backend in `backend-go/`. It keeps:
  - the same API: all 64 routes plus `/health`, the same JSON values, and the same refusals with the same status and
    `detail.code`;
  - the same database file and schema (Alembic `0013`), the same photo folder and data folder, and the same
    frontend;
  - the same environment variables: `DATABASE_URL`, `DATA_DIR`, `TZ`, `DEFAULT_LANGUAGE`, `CORS_ORIGINS`,
    `INBOUND_SECRET`, `INFOMANIAK_AI_TOKEN`, `INFOMANIAK_AI_PRODUCT_ID`, `AI_MODEL`, `AI_CALLS_PER_HOUR`, `AI_FAKE`,
    `BRING_FAKE`, and the hub client's `HUB_URL`, `HUB_PUBLIC_URL`, `HUB_APP_KEY`.
- **Every feature, 1:1** (Andreas): recipes and photos, import from links, text and mails, AI scan, translate and
  categorize, plan and weeks, use-up and pantry, suggestions, shopping list and Bring, Swissmilk search, settings,
  inbox.
- The way back stays open. Whatever Go writes (times, booleans, text, JSON columns) is byte-identical to what Python
  writes, so Python can take over the same database at any time.
- The NAS can switch Python ↔ Go with `scripts/nas-update.sh`, and backups and rollback work for both.

## Non-goals and anti-goals

- No new features, no API cleanups and no schema change. The backend is frozen from this design until the NAS
  switch.
- No change to the frontend, nginx, the frontend image or the Cloudflare email worker.
- Python is not deleted in this PR. That happens after the NAS has run Go and Andreas says so.
- A failure, even if it compiles:
  - any change to stored values;
  - any refusal Python gives that Go lets through, above all around logins (outside/Cloudflare rules, CSRF,
    parents-only), the inbound mail secret and link fetching (home network);
  - touching real data.

## Constraints

- Tests use invented data only. Never the NAS database, `backend/data`, `data/`, real keys or `.env` files.
- Go runs in Docker only (`scripts/go-dev.sh`, copied from family-hub with `GO_DIR=backend-go`). Nothing gets
  installed on the laptop. Check `df -h /home` before image builds and stop under 3 GB. Never `docker prune`; never
  touch containers this work didn't start.
- No other repo starts the meal planner's Python in its tests or CI (checked), so no PRs elsewhere.
- This repo's own browser tests (`e2e/`) start the Python backend in `playwright.config.ts`.

## Approaches

1. **A Go port next to Python, switched by image (picked).** This is the path proven by four earlier moves.
2. *Go in front of Python, forwarding the routes not yet ported.* Rejected: both would run on the NAS during the
   move, which costs more RAM. That is the opposite of the goal.
3. *Rewriting directly in `backend/` and deleting Python along the way.* Rejected: it loses the reference that the
   parity and contract checks compare against, and it closes the way back.

## How (decided)

### Stack: the same as the four migrated apps (Andreas: keep them similar)

| | survey · inventory · hub · brightville | meal-planer |
|---|---|---|
| HTTP/API | Huma v2.41 on net/http | same |
| Database | sqlc v2 (sqlite engine) + mattn/go-sqlite3 v1.14.55, one connection | same |
| Logging | slog | same |
| Go | `go 1.26.10` in go.mod; built on `golang:1.27.5-trixie`, runs on `debian:trixie-slim` | same |
| Image | `ENTRYPOINT ["<app>"]`, `CMD ["serve"]`, `MALLOC_ARENA_MAX=2` | binary `meal-planner` (the repo name without `family-`, as survey/hub/inventory); libvips42t64 as in survey and hub, `VIPS_BLOCK_UNTRUSTED=1` as in hub |
| Layout | `cmd/<app>/main.go` + `internal/{api,apierr,apitest,auth,config,db,people,pytext,…}` | same |
| Shared module | `github.com/frankandreas/family-hub/go` v0.1.0–v0.2.0 | **v0.3.0**: the only version that passes on the hub's shared e-mail address (`Email`, `EmailShared`), which the planner stores (`0012`), and tells a colour `""` from none |

Names follow the GitHub repo `FrankAndreas/family-meal-planner`, as brightville's did during its trial (my call: CI may
only push under the repo's own package path). The module is `github.com/frankandreas/family-meal-planner/backend-go`.
The image is `ghcr.io/frankandreas/family-meal-planner/backend-go`, with a new CI job beside the Python one.

New in this app (not in the earlier four): `golang.org/x/net/html` to read recipe pages (JSON-LD, microdata) and
HTML mails, and the standard library's `net/mail`/`mime/multipart` for recipe mails.

### Database

- Go opens the existing file, reads `alembic_version`, and refuses to start on anything but `0013`, as the hub's Go
  backend does. There is no migration runner until the first schema change after the switch.
- In an empty database, Go creates the schema exactly as Alembic leaves it, including the `alembic_version` row and
  the settings row (`ensure_settings`). This is checked with `dump-schema.sh`.
- Stored formats are byte-identical to Python's: times as `YYYY-MM-DD HH:MM:SS.ffffff`, booleans as 0/1, and JSON
  columns with the same separators and key order. A write finishes when the client hangs up.
- A `healthcheck` command (as brightville, hub and inventory have) for the compose line that fits both backends.
- `backup <path|->` and `restore <path|->` commands (in task 1, brightville's `4905f74`): VACUUM INTO + quick_check;
  restore refuses a file that isn't this app's database or has another schema version. `nas-update.sh` needs them,
  because the Go image has no Python.

### Logins (`auth`)

- These come from the hub client: the `hub_session` cookie or `Authorization: Bearer` at home; from outside
  (`Cf-Connecting-Ip`), only the Cloudflare Access assertion (`Cf-Access-Jwt-Assertion`) with the outside IP.
- On top of the client come:
  - the CSRF header (`X-Requested-With: meals`) on changes made with the cookie or from outside;
  - the refusal codes `not_logged_in` (401 with `WWW-Authenticate: Bearer`), `csrf`, `no_access`, `parents_only`
    and `hub_unavailable` (503);
  - `X-Hub-Renew: 1`.
- The people copy (`hub_people`) is ported with its refresh rules: once a minute, forced on a role change or a newly
  granted access, and forced once per person and login theme on a theme change. Hiding people the hub no longer
  lists and taking over the shared mail address are ported too.
- All Python refusal tests (`test_hub_login`, `test_outside_login`) are ported.
- No hub call, bcrypt or HTTP happens inside a database transaction.

### Outgoing HTTP

- **Link fetching** (recipe import, mail links) follows family-survey's `linkfetch`: the address is checked inside
  the dialler, for every hop, with no proxy. It keeps **Python's** limits and blocklist: 5 redirects, 3 MiB, a 10 s
  timeout per step and 30 s in total, NAT64 `64:ff9b::/96`, `::ffff:0:0:0/96`, site-local `fec0::/10`, the same
  User-Agent and the same accepted page types.
- **Infomaniak AI** (OpenAI-compatible), **Bring** (login session stored, `0010`; article names from the embedded
  `bring_articles.json`) and **Swissmilk** (search with a cache and in-flight de-duplication): ported with their
  fakes (`AI_FAKE`, `BRING_FAKE`) and their limits (`AI_CALLS_PER_HOUR`, image/text/ingredient/step caps).

### Pictures and big requests

- Photos, scan pictures and mail-attachment thumbnails go through the shared `pictures` module (JPEG/PNG/WebP/GIF/
  HEIC in, JPEG out). It keeps Python's sizes and qualities:
  - photos: 1600 px at quality 85;
  - cards: 640 px at 80;
  - inbox thumbnails: 320 px at 80;
  - AI images: 2000 px at quality 90;
  - Swissmilk thumbnails: 320 px at 85;
  - at most 64 megapixels decoded;
  - names `[0-9a-f]{32}.jpg`.
- Python's 25 MiB limits on uploads, mail bodies and scans (at most 10 images) stay.
- **Memory:** brightville's `memtrim` (debounced `debug.FreeOSMemory` + `malloc_trim(0)`) is called after the big
  requests (mail arrival, scan upload, photo upload). The memory run then has to show the drop 30 s later.

### Time

`TZ` (default Europe/Zurich), with the time zone database embedded (`time/tzdata`).

### Tests

- Each Python test file is ported 1:1 (`test_foo_bar` → `TestFooBar`, same assertions), using the fake hub from
  `hub/fakehub` and invented data.
- `test_openapi_snapshot` and `test_architecture` are Python-specific. They are replaced by the API types check
  (`compare-api-types.sh`) and by keeping `scripts/api-types.sh` working against Go.
- **Browser tests:** `playwright.config.ts` gets a switch (an env variable) that starts the Go backend instead of
  Python. CI runs the suite against both until Python goes. This is my call: it is the only test of the whole page
  against Go before the NAS.

### Proof against Python and the switch

- `migration-verifier` with the strictest tools (family-hub `1d411b4`, family-inventory `9f96093`):
  - test parity;
  - contract check with data swap;
  - API types;
  - memory at rest and 30 s after a 25 MiB mail and a 10-picture scan.
- The switch:
  - **Compose healthcheck:** a line that works for both images, replacing today's `python3` one.
  - **`GOMEMLIMIT=64MiB`.**
  - **`nas-update.sh`:** adapted from brightville's at `7d6810a`, with its `test-nas-update.sh`, because today's
    script backs up with Python inside the container.
  - **`README_DOCKER.md`:** "Trying the Go backend", using `deploy-nas.sh`.

## Tasks (sketch for the plan)

Large app: each task goes to `go-porter`, followed by a review (`migration-reviewer`).

1. **Skeleton:** module, config, database open/create/refuse, settings row, health, CORS, error format, the
   `healthcheck`, `backup` and `restore` commands, Dockerfile, CI job.
2. **Logins and people:** auth, CSRF, outside rules, hub people refresh, users and settings routes.
3. **Recipes and photos:** recipes CRUD, ratings, scaling, categories, photos/cards, pictures, memtrim.
4. **Link fetching and recipe reading:** fetch, JSON-LD, microdata, ingredient parsing, importer.
5. **Inbox and mails:** inbound mail (secret), mail parsing, inbox routes (URL, text, scan, attachments,
   thumbnails, raw, process).
6. **AI:** scan, translate, categorize, rate limit, fake.
7. **Plan, weeks, use-up, pantry, suggestions, stats.**
8. **Shopping list and Bring.**
9. **Swissmilk search.**
10. **Browser tests against Go** and the API types check.
11. **Proof against Python** (`migration-verifier`).
12. **The switch files** (healthcheck, `nas-update.sh` with its test, README).

Then a security review and a whole-branch `migration-reviewer` run before the PR.

## Deliberate differences (expected; the porters and the proof add to this list)

Found by `scripts/contract-check.sh` (the proof); the first group was in the list before.

**Requests and answers**
- Strict types: Pydantic coerces `"5"`, `5.0` and `1` for a bool; Huma doesn't. Kept strict after the API types
  check shows the page never sends such values.
- 422 details are worded differently and have no `input` field. The status and any `detail.code` are the same. For a
  broken JSON or NaN the place is `['body']` in Go (Python: `['body', 1]`, `['body', 'servings']`).
- Whole numbers print as `4` in Go, `4.0` in Python (servings, amounts, people, factor, rating_avg).
- Login and the CSRF header are checked before the body is read: a request without them and with a broken body is 401 or
  403 in Go, 422 in Python. A body that is not UTF-8 is 422 (Python 400).
- An empty query value (`?people=`, `?size=`, `?start=`, `?before=`, `?slot=`) and `null` for an optional number or list
  (`"steps": null`, a shopping extra's `"amount": null`) count as not given or empty in Go; Python answers 422.
- A repeated query key: Go takes the first value, Python the last.
- A trailing slash is 404 in Go (Python 307); an unknown photo name is `photo_not_found` (Python: `Not Found`).
- HEAD is answered on every GET route in Go (`Allow: GET, HEAD`); Python 405. Python adds `Content-Type: application/json` to 204 answers.
- Python's 500 for a recipe id beyond 64 bits and for a week past year 9999 do not exist in Go (422, and a five-digit year).
- `ai_limit` counts its minutes from the backend's own clock and can differ by one.
- Dates are accepted only as `YYYY-MM-DD` with years 0001 to 9999; pydantic also took timestamps and digit strings.
  Date inputs carry a `pattern` in the OpenAPI document (Python's has none; the generated types ignore it).
- JSON bodies are limited to 1 MiB in Go, except recipe create and update (26 MiB); Python had no limit below nginx's
  26m.
- `?people=0x1p1` (a hex float) is 200 in Go and 422 in Python.
- Ratings by people of the same name are tie-broken by user id.
- `scripts/compare-api-types.sh --full` still shows route items (operation ids, the `receive_mail` docs, image content
  types, nullable query parameters); the frontend's types use none of them.

**Photos and mails**
- **Photo bytes:** libvips encodes JPEGs differently from Pillow. The format, size limits and quality setting are
  the same, but the files are not byte-identical.
- CMYK JPEG photos are converted with libvips' CMYK profile, so colours differ from Pillow's naive conversion (closer
  to how browsers show them; phones never send CMYK).
- Malformed `From` headers, base64 with `=` mid-stream, a first header line that starts with whitespace and RFC 2231
  parameters with duplicate or gapped indexes are read differently.
- BMP and TIFF photos are refused in Go (`400 photo_unreadable`); Python accepts them. A scanner that sends TIFF by mail
  would no longer reach the AI: the picture can't be read, so the recipe is read without it.
- Photo uploads beyond 3 waiting for the picture slot are answered `503 busy` (Python queued them all, each holding up to
  25 MiB).
- Streamed answers (attachments, thumbnails, raw mail, Swissmilk photos) carry no `X-Hub-Renew`.
- A mail the app builds (a scan) differs in its headers, line breaks and an empty text part (Python: one newline).

**Calls to other servers**
- Same URLs, headers that matter and bodies' values. Go sends `Connection: close`, `Accept-Encoding: gzip`, UTF-8 in the
  `User-Agent` and its own client name; the AI request bodies are written without `\u` escapes and in another key order.
- **Bring!:** the client follows no redirects (Python followed GET 3xx and POST 301-303, also to other hosts, with the
  auth headers).
- **Link fetch:** multicast addresses are refused; the 10 s limit is per hop, not per socket step.
- **AI:**
  - the settings are read once at start;
  - the 90 s limit covers the whole exchange;
  - the answer is capped at 32 MiB;
  - AI pictures over 64 MP are skipped;
  - an answer that is not an object gives 502 (Python 500);
  - NaN or Inf in an answer counts as failed;
  - a redirect drops the token;
  - Unicode digits are not read as numbers;
  - pictures sent to the AI are re-encoded.
- The Swissmilk search limiter uses the app clock.

**Starting and logging**
- A database with another schema version, or a wrong `TZ`, refuses the start.
- No per-request access log.
- The hub's environment values are trimmed.
- A blank `DATABASE_URL` means the default.
- Environment values are read once at start.
- `AI_CALLS_PER_HOUR` takes ASCII digits only.

## Left to the builder

The package layout inside `backend-go/`, how the sqlc queries are split, and naming. The plan fixes the task briefs.

## Andreas's alone

Approving this design and the plan, merging, making the `backend-go` package public, and everything on the NAS.

# Meal planner backend in Go — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A drop-in Go backend in `backend-go/` that serves the meal planner's API (64 routes and `/health`)
exactly as the Python one does, on the same database, data folder and environment, so the NAS can switch either way
by image.

**Architecture:** `backend-go/` sits next to the untouched Python backend. It uses Huma on `net/http` and sqlc over
SQLite with one connection. Each Python module becomes a Go package of the same name (`fetch` → `internal/fetch`,
`hub_people` → `internal/people`, …), with the same function names in Go casing. Only `internal/api` knows HTTP,
mirroring Python's `*_api` modules; every other package also works outside a request, because the importer runs in a
goroutine of its own. Pictures go through the shared module's `pictures`, and logins through its `hub` client.

**Tech Stack:**
- Go (`go 1.26.10` in go.mod, built on `golang:1.27.5-trixie`, runs on `debian:trixie-slim` with `libvips42t64`).
- Huma v2.41.0, sqlc v2 (sqlite engine), mattn/go-sqlite3 v1.14.55.
- `github.com/frankandreas/family-hub/go` v0.3.0 (`hub`, `hub/fakehub`, `pictures`).
- `golang.org/x/net/html`, `golang.org/x/text`, `log/slog`, `time/tzdata`, standard `testing`.

**Spec:** `docs/superpowers/specs/2026-12-20-go-backend-design.md`

## Global Constraints

- **Python is the reference.** `backend/`, `tests/` and `e2e/tests/` are not changed by any task, except Task 9's
  backend switch in `e2e/playwright.config.ts` and its CI line. Where this plan and the Python code disagree on
  behaviour, Python wins, except for the spec's "Deliberate differences".
- **No new features, no schema change.** Alembic head is `0013`; any other `alembic_version` is refused at start by
  name.
- **Names:**
  - module `github.com/frankandreas/family-meal-planner/backend-go`;
  - binary `meal-planner`;
  - image `ghcr.io/frankandreas/family-meal-planner/backend-go`.
- **Places named elsewhere in this plan:**
  - "Inventory" means `~/work/family-inventory/backend/` on main.
  - "Hub" means `~/work/family-hub/backend/` on main.
  - "Brightville" means `~/work/brightville/backend/` on main.
  - "Survey" means `~/work/family-survey/backend/` on main.
  - "Trial tools" means `git show 1d411b4:scripts/<f>` in family-hub, plus `compare-api-types.sh` from
    family-inventory `9f96093`.
- **Errors** (as `errors.py`/`http_errors.py`):
  - The body is `{"detail": "<code>"}`, or `{"detail": {"code": …, <params>}}` when the code has params.
  - Validation answers 422 and never echoes what was sent.
  - `GET /nope` → 404 `{"detail":"Not Found"}`.
- **Login guards** run before the body is validated, in Python's order:
  1. no login → 401 `not_logged_in` with `WWW-Authenticate: Bearer`;
  2. a change without `X-Requested-With: meals`, sent with the cookie or from outside → 403 `csrf`;
  3. the hub is unreachable → 503 `hub_unavailable`;
  4. no access → 403 `no_access`;
  5. not a parent → 403 `parents_only`.

  Home or outside is told only by the presence of `Cf-Connecting-Ip`.
- **One database connection.** Inside `db.InTx`, use only the `tx`. Never call the hub, AI, Bring, Swissmilk or a
  link fetch, decode pictures or read files there.
- **Stored values are byte-identical to Python's:**
  - times as `YYYY-MM-DD HH:MM:SS.ffffff` (naive UTC);
  - dates as `YYYY-MM-DD`;
  - booleans as 0/1;
  - enums by Python's stored value;
  - JSON columns as SQLAlchemy's `JSON` writes them (`json.dumps` defaults: `", "` and `": "` separators,
    `ensure_ascii=True`).
- **Writes finish when the client hangs up** (detached context).
- **Limits kept exactly:**
  - uploads, mails and scans: 25 MiB, at most 10 scan images;
  - link fetch: 3 MiB, 5 redirects, 10 s per step, 30 s in total;
  - pictures: 64 MP decoded, photos 1600 px at q85, cards 640 px at q80, inbox thumbnails 320 px at q80, Swissmilk
    thumbnails 320 px at q85, AI images 2000 px at q90;
  - AI caps as in `ai.py`, `AI_CALLS_PER_HOUR`;
  - `STUCK_AFTER` 10 min.
- **Ported tests:** "port `tests/test_x.py`" means every test of that file, with the same assertions, named
  `test_foo_bar` → `TestFooBar`. A test that can't apply to Go is listed in the task's report with its reason; it is
  never dropped silently.
- **Tooling:** Go commands run through `GO_DIR=backend-go scripts/go-dev.sh`; nothing is installed on the host.
  Check `df -h /home` before building images, and stop under 3 GB. Never `docker prune`.
- **Test data is invented.** The repo is public: never read `data/`, `backend/data`, real keys or `.env` files.
- **Commits:** stage by path (`git add <files>`, never `-A`/`-a`). Conventional Commits with the session's trailers.
  Merging, the NAS and package visibility are Andreas's.

## Review Focus

1. **A recipe mail arrives while a parent's import is running** (the importer fetches links and asks the AI in its
   goroutine): the mail is stored at once and neither request waits on the other. → Task 6
   (`TestMailArrivesDuringAnImport`).
2. **The backend restarts in the middle of an import:** after 10 minutes the item shows as failed and can be
   processed again, with nothing written by just looking. → Task 6 (from `test_inbox_rules.py`, plus
   `TestImportCutOffByRestartCanRunAgain`).
3. **A 48 MP HEIC photo from an iPhone, 20 MB:** it is stored as a 1600 px JPEG, and memory falls back within 30 s.
   → Task 3 (`TestLargeHeicPhoto`), Task 10 (memory run).
4. **A recipe link that redirects into the home network,** or a name that resolves to `192.168.x.x`, `fd00::/8`,
   NAT64 or `::ffff:` space: refused at every hop with Python's code. → Task 4 (from `test_fetch.py`, plus
   `TestRedirectIntoHomeNetwork`).
5. **Python and Go take turns on one database file:** whatever one wrote, the other reads unchanged. → Task 1
   (format tests), Task 10 (contract check with data swap).

## Files

Paths are in `backend-go/` unless they name another folder.

| Where | What |
|---|---|
| `cmd/meal-planner` | `serve`, `healthcheck`, `backup <path\|->`, `restore <path\|->` |
| `internal/{apierr,opt,pytext,db,config}` | taken from inventory/brightville, adapted |
| `internal/auth`, `internal/people` | who is asking (`auth.py`); the hub's people (`hub_people.py`) |
| `internal/recipes`, `internal/scaling`, `internal/categories`, `internal/units`, `internal/photos`, `internal/memtrim` | recipes, scaling, categories, units, photos and cards, memory trim |
| `internal/fetch`, `internal/jsonld`, `internal/microdata`, `internal/ingredients`, `internal/swissmilk` | reading recipes from the web |
| `internal/ai` | Infomaniak client, fake, rate limit, prompts |
| `internal/mail`, `internal/inbox`, `internal/importer` | recipe mails, inbox rules and files, the import |
| `internal/plan`, `internal/weeks`, `internal/useup`, `internal/pantry`, `internal/stats` | the week plan and everything read from it |
| `internal/shopping`, `internal/bring` | shopping list; Bring client, fake, article names |
| `internal/api`, `internal/apitest` | routes, guards and JSON types (one file per Python `*_api`); the tests' world (fake hub, fake AI, fake Bring, fake resolver) |
| `scripts/` (repo root) | `go-dev.sh`, `dump-schema.sh`, `test-parity.sh`, `contract-check.sh`, `contract_session.py`, `measure-memory.sh`, `compare-api-types.sh`, `test-nas-update.sh` |

---

### Task 1: Skeleton, database, commands and CI

**Files:**
- Create: `go.mod`, `sqlc.yaml`, `Dockerfile`, `dev.Dockerfile`, `.dockerignore`, `cmd/meal-planner/{main,main_test}.go`,
  `internal/{apierr,opt,pytext}/*`, `internal/config/{config,config_test}.go`,
  `internal/db/{db,backup,restore,time,json}.go` with tests, `internal/db/{create_0013,schema_0013}.sql`,
  `internal/api/{api,health_test}.go`, `scripts/go-dev.sh`, `scripts/dump-schema.sh`
- Modify: `.github/workflows/pr-checks.yml`, `.github/workflows/ci-cd.yml`, `.github/dependabot.yml`

**Interfaces:**
- Produces:
  - `config.Settings` with `DatabaseURL`, `DataDir`, `Location *time.Location`, `DefaultLanguage`, `CORSOrigins []string`,
    `InboundSecret`, `AIToken`, `AIProductID`, `AIModel`, `AICallsPerHour int`, `AIFake bool`, `BringFake bool`.
    Also `config.FromEnv(getenv func(string) string) (Settings, error)` (Python's defaults; a bad `TZ` is an error) and
    `(Settings).LogSummary()` with Python's three start lines.
  - `db.Open(url string) (*sql.DB, error)` and `db.Setup(*sql.DB) error`. `Setup` creates `0013` plus the settings
    row in an empty file, adds the settings row if it is missing, and refuses any other version naming it. Also
    `db.InTx(ctx, *sql.DB, func(*q.Queries) error) error`, `db.Time` / `db.NullTime` (Python's format),
    `db.JSON[T]` (Python's `json.dumps` bytes), `db.Backup(url, dest string, out io.Writer) error` and
    `db.Restore(url, src string, in io.Reader) error`.
  - `apierr.New(status int, code string, params map[string]any) error` and `apierr.NotFound(code)`, written as the
    Python `detail`.
  - `pytext.Strip`, `pytext.Casefold`, `pytext.Len`.
  - `api.Deps{DB *sql.DB; Settings config.Settings; Now func() time.Time}` (later tasks add fields) and
    `api.New(Deps) http.Handler`.

- [ ] **Step 1:** Copy the tooling:
  - `go-dev.sh` from the hub's `scripts/` (with `GO_DIR=backend-go`) and `dev.Dockerfile` from the inventory
    (with sqlc);
  - the skeleton packages from the inventory, renamed;
  - `dump-schema.sh` from the trial tools, writing both SQL files from Alembic head `0013` with the repo's venv.

  Commit the two SQL files.
- [ ] **Step 2: failing tests.**
  - Port `tests/test_health.py` and `tests/test_startup.py`.
  - Port `tests/test_migrations.py`: `test_fresh_database_upgrades_to_head`, `test_setup_is_idempotent` and
    `test_constraints_are_named` against Go's `Setup`. The tests of Alembic's own steps (`0008`–`0012`,
    backfills, `test_migration_matches_models`) are Python's and stay there; list them in the report.
  - Add:
    - `TestSetupRefusesOtherVersions`: `0012` and `0014` are refused by name.
    - `TestFreshSchemaMatchesAlembic`: Go's fresh database dumps identical to `schema_0013.sql`.
    - `TestTimeFormat`: `2026-12-20 07:05:03.000400`, read back equal.
    - `TestJSONLikePython`: `["Ä", {"a": 1}]` → `["\u00c4", {"a": 1}]`.
    - `TestBackupRestore` and `TestRestoreRefusesWhatIsNoDatabase` (the hub's).
    - `TestUnknownPathsAndMethods`: 404 `Not Found`, 405 `Method Not Allowed`.
    - `TestCORS`: off without `CORS_ORIGINS`; with it, the origin is allowed and `X-New-Token` is exposed.

  Run `GO_DIR=backend-go scripts/go-dev.sh go test ./...` → FAIL.
- [ ] **Step 3:** Implement:
  - `serve --port N` (default 8000, as the hub's) and stops gracefully: wait for `Shutdown` to finish, up to 8 s.
  - `healthcheck` GETs `http://localhost:8000/health`.
  - `Restore` checks the file before copying with SQLite's online-backup API: `SQLite format 3`, `quick_check`,
    table `alembic_version` at `0013`.

  Run → PASS. `go vet ./...` must be clean.
- [ ] **Step 4:** Check `df -h /home`, then `docker build backend-go`. `meal-planer healthcheck` must exit 0 in the
  running container.
  - In `pr-checks.yml`, add a job "Go backend tests" as the inventory's, including the check that sqlc's output is
    up to date.
  - Add a `backend-go` entry to `ci-cd.yml`'s image matrix.
  - Add Dependabot `gomod` and `docker` entries for `/backend-go`.
- [ ] **Step 5:** Commit `feat(go): skeleton, database, commands and CI job`.

### Task 2: Logins, people, users and settings

**Files:**
- Create: `internal/auth/*`, `internal/people/*`, `internal/apitest/*`, `internal/api/{users,settings}.go`,
  `internal/settings/*` with tests
- Test: ported `test_hub_login.py`, `test_outside_login.py`, `test_settings.py`

**Interfaces:**
- Consumes: `hub.Client`, `hub.Login`, `fakehub.New` (v0.3.0) and Task 1's `db`, `apierr`, `api.Deps`.
- Produces:
  - `auth.User` (the users row: `ID`, `HubID`, `Name`, `Role`, `IsParent()`, `Theme`, `Email`, `Language`, …).
  - Huma middlewares `auth.LoggedIn(api)` and `auth.Parent(api)`, applied per operation, plus
    `auth.FromContext(ctx) *auth.User`.
  - `X-Hub-Renew: 1` on renewing logins.
  - `people.Refresh(ctx, db, login, force bool) (ran bool, err error)`.
  - `apitest.New(t) *apitest.World`, with `.Do(method, path, body, as *apitest.Person) *http.Response`,
    `.Parent(name)`, `.Child(name)`, `.Outside(person)`, `.Hub` (fakehub) and a `Clock`.

- [ ] **Step 1: failing tests:**
  - Port the three files.
  - Add `TestGuardOrder`: an unreadable body without a login → 401; a child on a parents' route with a bad body →
    403 `parents_only`; a change with the cookie but no header → 403 `csrf`, also for an invalid body.

  Run → FAIL.
- [ ] **Step 2:** Implement `_resolve` as in `auth.py`:
  - every branch, including the per-login theme forcing (`_forced_for` keyed by person and login key) and
    `wait_for_running`;
  - `hub.ErrUnavailable` → 503;
  - the hub call is outside any transaction.

  For `people`:
  - refresh at most once a minute, or when forced;
  - hide rows the hub no longer lists (`is_active` 0);
  - store `email` only when `EmailShared`;
  - store `""` and null colours as Python does (v0.3.0 tells them apart).

  Routes: `/api/config`, `/api/hub`, `/api/me`, `/api/users`, `/api/users/removed`, `DELETE /api/users/{id}`,
  `GET/PATCH /api/settings`. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): logins, people, users and settings`. → `migration-reviewer` (logins).

### Task 3: Recipes, photos and categories

**Files:**
- Create: `internal/{recipes,scaling,categories,units,photos,memtrim}/*`, `internal/api/recipes.go`
- Test: ported `test_recipes.py`, `test_ratings.py`, `test_scaling.py`, `test_categories.py`, `test_photos.py`

**Interfaces:**
- Consumes: Task 2's `auth`, `apitest`.
- Produces:
  - `photos.Store(ctx, data []byte) (name string, err error)` (`ErrUnreadable` → 400 `photo_unreadable`),
    `photos.Path(name) (string, bool)`, `photos.Card(ctx, name) (string, bool, error)`, `photos.Delete(name)`.
  - `photos.Downscale(ctx, data []byte, side, quality int) ([]byte, error)`.
  - `memtrim.Soon()`.
  - `recipes.Get(ctx, q, id, user)` and `recipes.Summary`.
  - `units.All`, `categories.All`, `scaling.Scale`, as Python's.

- [ ] **Step 1: failing tests:**
  - Port the five files.
  - Add `TestLargeHeicPhoto`: an invented 8000×6000 HEIC (made in the test with libvips) → a stored
    1600×1200 JPEG with no EXIF.
  - Add `TestPhotoCaching`: the cache headers on `/api/photos/{name}` and `?size=card` are byte-equal to
    Python's.

  Run → FAIL.
- [ ] **Step 2:** Implement routes `/api/recipes` (list, create, get, put, delete), `/api/tags`, `/api/units`,
  `rating`, `favorite`, `photo`, `photo-url` (via Task 4's fetch: leave a `PhotoFetcher` interface in `api.Deps`
  and wire the real one in Task 4) and `/api/photos/{name}`.
  - Copy brightville's `memtrim` and call `memtrim.Soon()` after every photo upload.
  - `pictures.Start()` runs in `serve`.

  Run → PASS.
- [ ] **Step 3:** Commit `feat(go): recipes, photos and categories`. → `migration-reviewer` (data, files).

### Task 4: Fetching and reading recipes from the web

**Files:**
- Create: `internal/{fetch,jsonld,microdata,ingredients,swissmilk,text}/*`
- Test: ported `test_fetch.py`, `test_jsonld.py`, `test_ingredient_parse.py`, `test_swissmilk.py`

**Interfaces:**
- Produces:
  - `fetch.Fetcher{Resolve fetch.Resolver; Dial …}`: the zero value is real, and tests replace the fields.
    `(*Fetcher).Page(ctx, url string) (fetch.Page, error)`, with `Page{URL, ContentType string; Body []byte}`.
  - Errors `fetch.ErrRefused` and `fetch.ErrFailed`, with Python's codes.
  - `jsonld.Recipe(page) (recipes.Draft, bool)` and `microdata.Recipe(page) (recipes.Draft, bool)`.
  - `ingredients.Parse(line string) recipes.Ingredient`.
  - `swissmilk.Search(ctx, query string, lang string) ([]swissmilk.Result, error)` (cache and in-flight
    de-duplication as Python's), `swissmilk.Thumb(ctx, key) ([]byte, error)` and `swissmilk.Draft(page)`.

- [ ] **Step 1: failing tests:**
  - Port the four files.
  - Add `TestRedirectIntoHomeNetwork`: public → 302 to `http://192.168.1.2/` → refused; a name resolving to
    `fd00::1`, `64:ff9b::c0a8:0102`, `::ffff:192.168.1.2` or `fec0::1` → refused; the socket check catches a second
    DNS answer.

  Run → FAIL.
- [ ] **Step 2:** Implement `fetch` after survey's `linkfetch`, with Python's limits, blocklist, User-Agent
  `Mozilla/5.0 (Menüplaner; family use)` and page types. HTML is read with `golang.org/x/net/html`. Wire
  `photo-url` from Task 3. Run → PASS.
- [ ] **Step 3:** Commit `feat(go): fetching and reading recipes`. → `migration-reviewer` (home network).

### Task 5: AI: scan, translate, categorize

**Files:**
- Create: `internal/ai/*`, `internal/api/{ai,categorize}.go`, the translate route in `internal/api/recipes.go`
- Test: ported `test_ai.py`, `test_translate.py`, `test_categorize.py`

**Interfaces:**
- Produces:
  - `ai.Client` interface: `Read(ctx, text string, images [][]byte) (recipes.Draft, raw string, err error)`,
    `Translate(ctx, draft, lang)` and `Categorize(ctx, recipes)`.
  - `ai.Infomaniak` and `ai.Fake` (chosen by `AI_FAKE`).
  - `ai.TakeCall(ctx, q, user, purpose string, itemID, recipeID *int64) error`, which refuses with Python's code
    after `AI_CALLS_PER_HOUR`.
  - `ai.Settings.Enabled()`.

- [ ] **Step 1:** Port the three files (the HTTP fake as Python's). Run → FAIL.
- [ ] **Step 2:** Implement:
  - prompts and caps copied verbatim from `ai.py`;
  - images through `photos.Downscale(…, 2000, 90)`;
  - the call counted in its own short transaction, before and outside the HTTP call;
  - routes `/api/ai/status`, `/api/ai/usage`, `GET/POST /api/recipes/categorize` (registered before
    `/api/recipes/{id}`) and `POST /api/recipes/{id}/translate`.

  Run → PASS.
- [ ] **Step 3:** Commit `feat(go): AI scan, translate and categorize`.

### Task 6: Recipe mails, inbox and import

**Files:**
- Create: `internal/{mail,inbox,importer}/*`, `internal/api/inbox.go`
- Test: ported `test_mail.py`, `test_inbound.py`, `test_inbox.py`, `test_inbox_rules.py`, `test_paste_text.py`,
  `test_scan.py`, `test_importer.py` (reusing `tests/mails.py`'s invented mails as `testdata/`)

**Interfaces:**
- Consumes: Tasks 3–5 (`photos`, `fetch`, `jsonld`, `microdata`, `swissmilk`, `ai`).
- Produces:
  - `mail.Summarize(raw []byte) mail.Summary`, `mail.Attachment(raw, i) (ctype string, data []byte, ok bool)`,
    `mail.Content(raw) mail.Content` and `mail.Build(…)` (for tests).
  - `importer.Importer{…}.Start(itemID, userID int64)`, which runs in a goroutine. Tests call `.Wait()` first.

- [ ] **Step 1: failing tests:**
  - Port the seven files.
  - Add `TestMailArrivesDuringAnImport`: an import blocked in a fake fetch; `POST /api/inbound` answers within
    1 s and is stored.
  - Add `TestImportCutOffByRestartCanRunAgain`: an item `processing` since 11 min → shown as failed;
    `process` → 202 and it runs.
  - Add `TestInboundSecret`: a missing, wrong, or right-length wrong secret is refused as Python refuses it; an
    empty `INBOUND_SECRET` refuses every mail. The comparison is constant-time.

  Run → FAIL.
- [ ] **Step 2:** Implement the 12 inbox routes. The raw mail and scan files go in Python's folders and names
  (`inbox_files.py`).
  - Body limits: 25 MiB via `Content-Length` and while reading.
  - `memtrim.Soon()` after a mail arrives, after a scan is uploaded and after each import.
  - The importer never holds a transaction while fetching or asking the AI.

  Run → PASS.
- [ ] **Step 3:** Commit `feat(go): recipe mails, inbox and import`. → `migration-reviewer` (files, secret,
  concurrency).

### Task 7: Plan, weeks, use-up, pantry, suggestions, Swissmilk search

**Files:**
- Create: `internal/{plan,weeks,useup,pantry,stats}/*`, `internal/api/{plan,useup,suggestions,swissmilk}.go`
- Test: ported `test_plan.py`, `test_close_history.py`, `test_weeks.py`, `test_use_up.py`, `test_pantry.py`,
  `test_suggestions.py`, `test_swissmilk_api.py`

**Interfaces:**
- Consumes: `config.Settings.Location`, Task 2's `apitest.World.Clock`, Task 4's `swissmilk`.
- Produces: `weeks.Of(day time.Time) (start, end)` and `plan.Week(ctx, q, start)`, which Task 8 uses.

- [ ] **Step 1:** Port the seven files. Add `TestWeekAroundMidnightInZurich`: `2026-12-20 23:30 UTC` is Monday
  the 21st at home. Run → FAIL.
- [ ] **Step 2:** Implement the routes:
  - the 8 plan routes;
  - `/api/use-up` and `/api/ingredient-names`;
  - `/api/suggestions`;
  - `/api/use-up/swissmilk` and `/api/use-up/swissmilk/photo/{key}`.

  Run → PASS.
- [ ] **Step 3:** Commit `feat(go): plan, use-up, suggestions and Swissmilk search`.

### Task 8: Shopping list and Bring

**Files:**
- Create: `internal/{shopping,bring}/*`, `internal/bring/bring_articles.json` (copied, embedded), `internal/api/shopping.go`
- Test: ported `test_shopping.py`, `test_shopping_api.py`, `test_bring.py`, `test_bring_names.py`

**Interfaces:**
- Produces: the `bring.Client` interface (Python's `BringClient` protocol) with `bring.HTTP` and `bring.Fake`
  (password `"wrong"` is refused, an item `"FAIL"` fails), chosen by `BRING_FAKE`.

- [ ] **Step 1:** Port the four files. Run → FAIL.
- [ ] **Step 2:** Implement:
  - the 5 Bring routes and the 8 shopping routes;
  - the Bring session stored as Python stores it (`0010`);
  - Bring calls made outside transactions.

  Run → PASS.
- [ ] **Step 3:** Commit `feat(go): shopping list and Bring`. → `migration-reviewer` (data, outgoing calls).

### Task 9: Browser tests, API types, error texts, layering

**Files:**
- Modify: `e2e/playwright.config.ts` (backend command only), `.github/workflows/pr-checks.yml`
- Create: `scripts/compare-api-types.sh` (from the trial tools), `internal/api/errortexts_test.go`,
  `internal/api/layering_test.go`

- [ ] **Step 1:** `E2E_BACKEND=go` makes `playwright.config.ts` start `backend-go`'s binary instead of uvicorn,
  with the same env and `serve --port 8100`. `E2E_GO_BINARY` is the path, built beforehand. The default stays Python.
  - In CI, add a matrix `backend: [python, go]` to "Browser tests"; the Go leg builds the binary with
    `actions/setup-go` and `libvips-dev` from apt (cgo).
  - Locally, don't run the Go leg while the frontend is being edited (Vite HMR).
- [ ] **Step 2:** Port `tests/test_error_texts.py`: every code in `apierr.New`/`NotFound` calls across `internal/` has
  a text in both frontend locales. Port `tests/test_architecture.py` as `TestOnlyAPIKnowsHTTP`: no package but
  `internal/api`, `internal/auth` and `cmd` imports `net/http` server types or Huma.
  - Exception: `fetch`, `ai`, `bring` and `swissmilk` are clients, and they may use `net/http`'s client.
- [ ] **Step 3:** `scripts/compare-api-types.sh`: the TypeScript types made by `scripts/api-types.sh` from Go's
  OpenAPI equal those from Python's, apart from listed differences. Run the e2e suite against Go locally once, and
  fix what fails in `backend-go` only.
- [ ] **Step 4:** Commit `test: the browser tests run against the Go backend too`.

### Task 10: Proof against Python (`migration-verifier`)

**Files:**
- Create: `scripts/{test-parity.sh,contract-check.sh,contract_session.py,measure-memory.sh}` (trial tools, adapted)
- Modify: the spec's "Deliberate differences" (only with what is accepted)

- [ ] **Step 1:** **Test parity:** every Python test has a Go counterpart, or a reason in a committed list.
- [ ] **Step 2:** **Contract check:** every route, with invented data, against both backends. Compare values and
  refusals (status and `detail.code`). Then the **data swap**: Go writes and Python reads, and the other way
  round, with stored rows compared byte for byte.
- [ ] **Step 3:** **Memory:**
  - at rest;
  - during and 30 s after a 25 MiB mail;
  - during and 30 s after a 10-picture scan;
  - during and 30 s after a 20 MB HEIC photo.

  Python and Go side by side, with `GOMEMLIMIT=64MiB`.
- [ ] **Step 4:** Every difference is fixed in Go or, if it only concerns inputs the page never sends, added to
  "Deliberate differences". Commit `test: proof of the Go backend against Python`.

### Task 11: The switch files

**Files:**
- Modify: `docker-compose.yml` (healthcheck for both, `GOMEMLIMIT=64MiB`, image comment), `scripts/nas-update.sh`,
  `README_DOCKER.md`
- Create: `scripts/test-nas-update.sh` (brightville `7d6810a`), its CI job

- [ ] **Step 1:** The healthcheck line:
  `meal-planner healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen("http://localhost:8000/health")' 2>/dev/null || exit 1`.
- [ ] **Step 2:** Adapt brightville's `nas-update.sh` (the app name `meals`, `BACKUP_DIR`, backup name
  `meals-*.sqlite.gz`, the health URL, `BACKUP_KEEP`/`BACKUP_MIN_DAYS` as today). Backup and restore must work
  whichever backend runs, falling back to a one-off container. Port `test-nas-update.sh` and run it.
- [ ] **Step 3:** In `README_DOCKER.md`, add "Trying the Go backend": the one-time compose edit, then
  `deploy-nas.sh`, the checklist (log in at home and from outside, add a recipe with a photo, send a recipe mail
  and import it, plan a week, shopping list to Bring, `docker stats`, next morning's `logs/update.log`), and the
  way back.
- [ ] **Step 4:** Commit `feat: the NAS can switch between the Python and the Go backend`.

### Finish

- [ ] Security review of the branch (`/security-review` scope: logins, inbound secret, link fetching, file paths in
  photos/inbox, uploads).
- [ ] Whole-branch `migration-reviewer` run, with findings fixed.
- [ ] Check that `main`'s pipeline is green, merge `origin/main` if needed, push, and open the PR
  `feat: the backend in Go, next to Python`. The merge is Andreas's.

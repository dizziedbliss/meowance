# meowance

meow + attendance. A web app for MCE (Malnad College of Engineering) students: log in with your
own USN + birthday, and it pulls your attendance from the college's Contineo portal and tells you
how many classes you must attend (or can still skip) to stay out of the fine zone. Personal
project, not public yet.

Full plan & confirmed portal facts: `~/.claude/plans/meowance-attendance-portal.md`.

## Commands

- `go test ./...` / `go vet ./...` — Go tests and checks
- `go run ./cmd/devserver` — local API on :8787 against the **real** portal
- `go run ./cmd/devserver -fixture pkg/portal/testdata/dashboard.html` — local API serving the
  scrubbed fixtures (dashboard + `timetable.html` beside it) for any login (birthday `01012000`
  simulates a wrong login). `-addr` changes the port.
- `cd web && npm run dev` — Vite on **:5180** (all interfaces, so a Windows browser reaches it in
  WSL), proxies `/api` to :8787, or to `$MEOWANCE_API`. `npm run preview` uses :5181.
- `go run` doesn't reload: restart the dev server after Go changes. Stopping a `go run` task can
  leave the compiled `devserver` running; check the port with `ss -ltnp` and kill that pid.
- `cd web && npm test` / `npm run typecheck` / `npm run build`
- `go run ./cmd/demo [dashboard.html]` — print the bunk table for a saved dashboard

## Architecture

- **`pkg/portal`**: `client.go` logs into Contineo (GET login page → scrape Joomla CSRF token →
  POST `username` + `passwd`=DOB `YYYY-MM-DD` → follow 303s) with a fresh cookie jar per call, one
  retry on network failure only, and only before the POST went out (`errLoginSent`: a resent birthday
  could count as extra wrong tries on the portal's side); then, only if asked (`Extras`), this week's timetable and the
  calendar of events, in parallel in the same session, with the dashboard as Referer (best effort:
  nil on failure). `Client.Logf` logs
  one line per extra page (status/size/parsed), never credentials or URLs. `dashboard.go` parses the
  dashboard, including each course's CIE parts and total, row by row and cell by cell (an odd row,
  e.g. no attendance link or a "-" max, mustn't vanish or swallow the next); `timetable.go` the week
  (the faculty column isn't read; the class list page names the lecturer); `calendar.go` the semester
  dates, holidays, exam days and events (every sem and programme has its own COE page, `yearId`: the
  dashboard's Events link opens one, and that page's COE list gives the student's UG/MCA/M.Tech sem,
  newest id wins; no id is hardcoded). `calcache.go`: a warm instance keeps each parsed calendar 6h,
  keyed by Events link + programme + sem (it holds nothing personal), so only the first login per sem
  fetches it. Nothing else is cached server-side. `proxy.go`: with
  `OXYLABS_USERNAME`/`OXYLABS_PASSWORD` set, requests go through a sticky residential proxy session
  (the portal blocks datacenter IPs). Each login attempt is pinned to one session ID via its
  context; a 403 retires only that ID and retries. The handler gives a login 50s in all
  (`fetchBudget`), under Vercel's 60s cap. The login POST is sent
  exactly once per login (tests count it). The transport keeps `maxParallel+1` idle connections per
  host so the parallel page fetches reuse their tunnels.
- **`pkg/attend`**: pure bunk math over attended/conducted: `Recover` (classes in a row to reach a
  target), `CanBunk` (classes you can miss and stay at/above it). The math lives only here.
- **`pkg/api`**: `POST /api/attendance` `{usn, dob: DDMMYYYY, extras?: ["timetable","calendar","exams",
  "history:all","history:<code>","history:<code>@<attended>/<conducted>", "hallticket"]}` → `{student, courses,
  timetable?, calendar?, exams?, history?}`. The `@counts` form says the browser has that course's class
  list for those counts: if the fresh dashboard shows the same, the page isn't fetched and the course
  is left out of `history` with `need75`, `need85`, `skip85` and
  `cie`/`cieTotal`/`cieMax` per course. An extra not asked for is left out; asked but failed is
  `null`. The dashboard always comes back (the login lands on it). Validates MCE USNs (`4MC…`) and real dates. Error codes:
  `bad_input` 400, `bad_login` 401, `our_side` 502 (a proxied request got no
  answer, but a direct, credential-free check says the portal is up), `portal_down`/`portal_changed`/`portal_blocked` (portal 403s our
  IP) 502. `Cache-Control: no-store`.
- **Hall ticket** (`pkg/portal/hallticket.go`): the dashboard prints a `hallticket<sem>` form only around
  exams; then the reply has `hallTicket: {sem}` and the web shows a download row. The `hallticket` extra
  posts that form and returns `hallTicketFile` (base64 PDF, max 3 MB, never cached). The portal answers
  that POST with a PDF (Max, 2026-12-03); anything else, or over 3 MB, counts as a failure (check the
  `hall ticket:` log).
- **`api/attendance.go`**: the Vercel Go function; just wraps `pkg/api` with the real client.
- **`api/feedback/index.go`** (own folder: two `Handler`s can't share a Go package): `POST
  /api/feedback {usn, message}` emails Max through Resend (`pkg/api/feedback.go`, plain text, stdlib
  HTTP). Env: `RESEND_API_KEY`, `FEEDBACK_FROM` (`meowance <feedback@dizziedbliss.lol>`, verified
  for sending in Max's own Resend account, no Vercel integration: it needs a DNS-owned domain),
  `FEEDBACK_TO` (Max's inbox; never in the repo). Missing env → 503 `feedback_off`; the devserver
  logs feedback instead. Limits: 1000 chars, 5/IP/hour, 100/instance/hour; failed sends don't count.
  The USN is whatever the browser sends (not verified).
- **Notes sharing** (`pkg/notes`, `pkg/api/notes.go`, `api/notes/index.go`, web `lib/notes.ts` +
  `components/Notes.tsx`): students share note files per course. A portal-verified login (`POST login`)
  returns a 7-day HMAC token (`NOTES_TOKEN_SECRET`) so posting works when the portal sleeps. Files live in
  Max's Google Drive (`drive.file` scope, OAuth refresh token in `GOOGLE_*` env, one folder per
  course: `meowance/notes/<course>/`, since a course code already says its sem and branch; anyone can
  upload to any course code, including other branches'); the browser uploads straight to a Drive session URL (Vercel
  caps bodies at 4.5 MB, hence the `connect-src https://www.googleapis.com`). Students only see our
  `/api/notes?file=<id>` link, which redirects to the store, so the files can move to another account or
  backend without breaking links (`Store` interface: Drive, MemStore for dev). Rows (notes, votes, reports)
  are Neon Postgres via pgx (`DATABASE_URL`, `pkg/notes/schema.sql`, idempotent; created by hand, never
  automatically). A note is `pending` until the store confirms the upload, then `live`; 5 notes a day per USN,
  enforced atomically in the repo. Notes show a random funny label, never the USN. Reports email Max.
  The Postgres test (`NOTES_LIVE_DB=1`) runs in a throwaway schema and refuses if it isn't in it.
  Env on Vercel (Production): `GOOGLE_CLIENT_ID/SECRET/REFRESH_TOKEN`, `NOTES_TOKEN_SECRET`, `DATABASE_URL`
  (Neon, pooled), optional `NOTES_ORIGINS` (extra comma-separated page origins allowed to upload; the prod URL
  is built in). Takedown: reports email Max the note id; `go run ./cmd/notesadmin remove <id>` (needs
  `DATABASE_URL` and the `GOOGLE_*` vars in the shell) deletes the file and the row. Course folders are found
  by name and the oldest wins (`orderBy=createdTime`), so two cold instances racing to make one agree.
  Files open in Drive's viewer (`/file/d/<id>/view`), not as a download. The uploader can delete their own
  note and anyone can take their upvote back (`delete`, `unvote`); `mine` tells the page which notes of a
  course are the student's and which they upvoted (it only asks when a login is already saved).
- **`cmd/devserver`**: same handler locally, optional fixture mode; notes run fully in memory there.
- **`web/`**: Vite + React 19 + Tailwind v4. `lib/verdict.ts` turns the API numbers into the copy
  (zones, "attend N more classes", lives); `lib/week.ts` tags each timetable class from its subject's
  zone (bunkable / show up / don't you dare); `lib/scores.ts` the CIE verdicts; `lib/cgpa.ts` the scores → "target" tab (needed SGPA, a grade + see marks per course, a course that tops out low is capped and the others cover for it; the see is shown out of 100, the portal's /50 doubled; the bands and pass rules are the 2024-25 handbook's, so the tab only shows for the 24 batch and older); `lib/events.ts`
  working days left, upcoming/past split, event tags; `lib/dates.ts` the portal's date formats and
  "today" in IST; `lib/history.ts` `classesLeft` (the portal's planned total minus held, 0 after the last
  working day: what "out of reach" uses) and `cappedTotal` (that total capped by credits x weeks: only for
  the predicted-bunks line and the timetable's "· N left" tag, the conservative guesses); `lib/cache.ts` which extras are stale (the timetable after the week, sem or
  section changes, the calendar after 7 days or a sem change, a course's class list when its counts change;
  a failed page waits 10 min before it's auto-fetched again) and merges replies into the cache, dropping
  last sem's courses; `wire` adds the `@counts` hints. Login fetches the dashboard + every class list +
  the calendar (all the home screen needs, so no second login); opening a tab fetches its page when
  stale; sync refreshes what the screen shows, and the server skips unchanged class lists. Zones come
  from the server's `need75`/`need85`, never the rounded percent. A reply that lands after a logout is
  dropped (`session` in `App.tsx`). `lib/vault.ts` keeps creds encrypted with a non-extractable
  WebCrypto key (IndexedDB) and the last dashboard in localStorage; logout wipes both.

## Conventions

- **MCE rules:** 85%+ safe ("purring"); 75–85 fine zone (pays a fine unless back to 85); under 75 dead
  zone (teachers cap at 75). Verdicts count **classes**, never days. The main verdict is
  "attend N more" (to 75 / 85), with the orange still-owe boxes. Predicted bunks (15% of the portal's
  planned total for the sem, minus bunks so far; the total leaves holidays out, checked against the
  real calendar 2026-11-13) are only a small extra line under each course, with the disclaimer in
  "facts to know": a prediction mustn't talk anyone out of classes, and teachers rarely take or
  enter every planned class. Never use the portal's "still to go" as classes really left: it's stale.
  "Out of reach" ("ur cooked") only when a target needs more than the portal's planned classes left,
  never from the credit cap: a course can meet more often than its credits, and undercounting tells
  someone it's hopeless when it isn't (shipped that way once, 2026-11-18, and pulled).
- **UI:** dark only, sharp corners, no boxed cards (rows split by hairlines), one loud element per
  screen, bottom nav is a background-less overlay over the dark fade, labels split by hairlines, active tab underlined in orange (Max rejected a solid bar: "ew"). No endless
  scroll: secondary content goes in sub-tabs or collapsibles. Tests are "cie", never "se". Copy is lowercase, dry gen-z; cat puns welcome
  (pawsent, lives, purring). **Write it the way Max talks**: u / ur / n / rn / tmrw / w, drawn-out vowels
  ("donneeee"), "heh", "lol", like his changelog posts in `data/board.ts`. Never polished-English lines
  ("nobody sees who posted it" got an "ewwww"). When unsure, copy the tone of the login errors. Max's own logos in `web/public/brand/`; never the college crest, never
  student or lecturer photos. Dept = the 2 letters in the USN.
- Credentials are never stored server-side or logged. Test fixtures are **mock data**: real page layouts, but
  every personal value invented (USN `4MC00AA000`, `STUDENT`, lecturers `FACULTY`, the generic
  avatar, and invented counts, class dates, CIE marks, exam dates, grades, section). Scrubbing names
  isn't enough; never commit real student data or HARs. Verify by parsing old vs new values.
- Go: stdlib-first. Web: exact-pinned deps, `npm ci`.
- Contributions are open (`CONTRIBUTING.md`); `components/Contribute.tsx` pins the repo link on the login
  and home screens. Outside PRs still go through Max's review before `main` (merging ships).
- `web/public/privacy/` and `terms/` are static pages (linked from the Google OAuth consent screen). When the
  app starts storing or sending something new about students, update `privacy/` in the same PR.

## Not built yet

- Timetable only shows the current week (no previous/next week).
- The SEE minimum (12 of 30 from the cies, 8 of 20 from the activities; `seeMin` in
  `lib/scores.ts`) and the CGPA target only show for the 24 batch and older (`onHandbookScheme`): the
  25-26 and 26-27 intakes' scheme changed and is unknown.
- Every course is assumed to be 3 cies + 2 activities, but lab courses have only activities and each
  course type has its own structure (Max, 2026-11-20; not mapped yet). A lab's activities may be
  counted as cies, and "to sit the see" is wrong for it. The see is only in exam history: the dashboard
  prints cie3 as `SEM`, and a test named SEM/SEE is read as the next cie (`nameActivities`).
- The CGPA target assumes every course's CIE is out of 50 (the portal's `cieMax` is only "usually" 50)
  and whole-or-half-mark totals; unconfirmed with real data. It has only been run on fixtures.
- The portal 403s Vercel's Mumbai IPs directly (seen 2026-11-13 on a preview without the proxy);
  through the Oxylabs proxy, prod reaches it (a fake USN gets 401 `bad_login` in ~3s). A real
  student login through prod still needs Max's own USN to confirm the full dashboard. The Oxylabs
  vars are set for Production only, so previews can't test the proxy.

## Deploy (Vercel)

- **Live:** https://meowance.vercel.app (project `dizziedbliss/meowance`, first deployed 2026-11-09).
  Firewall rule "attendance api limit": 60 requests/min per IP on `/api/attendance`, deny when
  exceeded (college Wi-Fi puts everyone behind one IP, so keep it generous). Previews are behind
  Vercel Authentication; use `vercel curl <url>` to test them.
- **Every push to `main` deploys production** (Vercel's Git integration, production branch `main`).
  `git.deploymentEnabled` is `{"**": false, "main": true}`: other branches don't deploy (a branch
  deploys if any rule matching it is true; unlisted branches would default to true). So merging to
  `main` is shipping: only with Max's OK. Previews by hand: `vercel deploy`. `.vercelignore` keeps
  `.env*`, `.vercel`, deps, builds and HARs out of CLI uploads.
- **CI** (`.github/workflows/ci.yml`) on pushes to `main` and every PR: gofmt, `go vet`, `go test
  -race`, and in `web/` `npm ci`, typecheck, tests, build. It reports; it doesn't block deploys.
- Shared Go code lives in `pkg/`, not `internal/`: Vercel compiles `/api` as its own package
  (`handler/api`), and Go forbids it importing another module's `internal/`.
- `vercel.json`: functions run in `bom1` (Mumbai, near the portal), 60s max; security headers on every
  path (CSP with `script-src 'self'`, so the build must never inline a script; `frame-ancestors 'none'`).
- Brute-force guard: per 15 min, 5 wrong birthdays per (USN, client IP) and 20 per USN overall →
  429 `too_many_tries`, portal not contacted. Attempts are reserved before the portal call (no
  parallel bypass), released on outages, cleared on a correct login. Never evicts a blocked key.
  (`pkg/api/guard.go`, in-memory per instance). Pair it with a Vercel firewall per-IP rate limit
  on `/api/attendance`.

## Known issues

- The guard is per warm instance, not global; the firewall rule is the cross-instance limit.
  `/api/attendance` and `/api/notes` (its login) are separate functions, so each has its own counts:
  before notes goes live, add the same per-IP firewall rule on `/api/notes`.
- When its table is full of live counts (100k keys in 15 min) the guard fails closed: new USNs get
  429 for up to a minute. Deliberate: fail-open was a bypass. Full sweeps are throttled to one per 10s.
- Login is only as safe as MCE's (USN + birthday).
- Notes need the Google OAuth app published ("In production"): in "Testing" mode Google expires the refresh
  token after 7 days and every notes call would answer 502 `storage_error`.
- A report is just an email; reported notes stay listed until Max runs `notesadmin remove`.
- Not done for speed: per-tab code splitting (React is most of the 290 KB; it'd save ~20 KB) and
  self-hosting the Google Fonts (one render-blocking stylesheet + 2 extra origins on a cold load).
- The predicted-bunks line can disagree with the main verdict (slab: "attend 3 more" above
  "predicted: even 75's out of reach"), since only the line uses the credit cap.
- A course with no attendance link has no class list, so its history counts as failed and the home
  screen retries it (a full portal login) every 10 min. Rare on real dashboards.
- The calendar is only shown when it's the student's own COE: a sem missing from the portal's COE list,
  or a failed fetch of it, gives no calendar (never another sem's, which would skew classes left).
- Hashed `/assets/*` are cached a year (`immutable`); `/brand/*` a day. The HTML stays revalidated.

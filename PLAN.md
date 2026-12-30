# Build plan — Event Management Platform

Brief: `~/Downloads/Take-Home Assignment — Event Management Platform.pdf`. Budget ~15h, hard cap 20h.

## Decisions (defaults, chosen for speed; revisit only if blocked)

| Topic | Decision |
|---|---|
| Track | Foundation + **Fullstack (Track 3)**; backend built to the Track 1 bar first (incl. recurring sessions) |
| Stack | Go 1.2x, chi router, oapi-codegen (spec-first), goqu + sqlx + pgx, Postgres 18, golang-migrate SQL files |
| Auth | **Ory Kratos** in docker-compose (API flows, session tokens); server resolves `X-Session-Token` via `/sessions/whoami` |
| Authz | one middleware + policy table `role_permissions(role, permission)` + field-level response filtering by permission (e.g. `event.roster.read`, `user.email.read`) |
| Conflicts | `tstzrange` + `EXCLUDE USING gist` on room and speaker (`WITHOUT OVERLAPS` temporal PK/UNIQUE in PG18 where it fits); race test with goroutines |
| Concurrent edits | `version` column, `ETag` / `If-Match` → 412 on mismatch, 428 if missing |
| Ids | PG18 `uuidv7()` defaults |
| Pagination | keyset cursor on (sort key, id), opaque base64 cursor |
| Partial updates | JSON Merge Patch; Go `Optional[T]` tri-state (absent / null / value) |
| Bulk invite | `Idempotency-Key` table; per-item results (207-style body), defined partial-success semantics |
| Audit | append-only `audit_log` (before/after jsonb), trigger blocks UPDATE/DELETE |
| N+1 | `?include=sessions,rooms` with batched queries; test counts queries via pgx tracer |
| Time | store `timestamptz` + event IANA `tz`; API returns UTC instant + local wall time + offset; seed includes DST-crossing events (e.g. America/New_York Mar 8 2026, Europe/London Oct 25 2026) |
| Seed | Go script, `COPY` bulk insert: 50 events, 5k users, 50k invitations; hostile-description event included |
| Agent | thin read-only CLI agent over the public API; LLM behind an interface (provider by env key); CI uses scripted fake model; 3 scripted scenarios |
| CI | GitHub Actions: `make up && make seed && make test`, race run, served-spec diff, agent demo. Contract = kin-openapi validation of every request/response in tests |
| Make | `make up && make seed && make test` under 5 min on clean Docker |

## Conventions
- No AI tool names in code, class names, comments, or commit trailers (user request). AI-WORKFLOW.md still names tools truthfully.
- Commits as repo-local identity (GitHub noreply), push to `nuwanpriyamal/event-management-platform` (private).

## Deliverables checklist
- [x] make up / seed / test on fresh clone
- [x] 3 ADRs (docs/adr)
- [x] AI-WORKFLOW.md (incl. one concrete wrong-code case)
- [x] TRADEOFFS.md
- [x] design diagram (docs/design.md, mermaid components + ERD)
- [x] git-ai notes pushed (`git push origin refs/notes/*`)

## Open (assumed, document in TRADEOFFS)
- Speaker = event member (user) assigned to a session.
- Invitation = pending membership with role; accept turns it active.

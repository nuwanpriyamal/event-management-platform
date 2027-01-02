# AI workflow

## In short

I chose the track, the mechanisms and the scope, and set the rule that decided when something was done:
a test only counts if it can fail, and a feature only works if it works on the seeded data in a real
browser.git-ai
records which lines it wrote (`git log --show-notes=ai`, `git ai stats`).

## Decisions I made

| Decision | Why |
|---|---|
| **Track: Foundation + Fullstack**, with the backend built to the Backend track's bar first | A client can only recover from a rejected change if the server rejects for the right reason and says why. |
| **Double-booking is blocked by the database** (PostgreSQL 18 `WITHOUT OVERLAPS`), not by application checks | A check in code can be raced; a constraint can't. |
| **Every edit carries the version it was based on** (ETag / If-Match) | The second of two editors must find out, not silently overwrite. |
| **Times that don't exist or happen twice are refused, never guessed** | A silent guess is how someone misses a keynote. |
| **Permissions are rows in a table, and they also filter response fields** | Adding a role must not mean editing code; an attendee must never receive emails. |
| **The agent's writes wait for my approval on the server**, not in the browser | A check in the browser, or in the model's instructions, can be bypassed. |
| **Scope of the UI:** the whole domain (create, edit, delete events, sessions, rooms, people), plus the redesign | The brief asks for CRUD over the domain; the design is a deliberate extra, noted in TRADEOFFS.md. |
| **What to leave out** (see TRADEOFFS.md) and keeping the git history unchanged | Rewriting history would break the git-ai evidence. |

## How I worked

1. **Read the brief for what was unclear** (is a speaker a user? is an invitation a membership? what
   should the second editor see?) and wrote each assumption into TRADEOFFS.md instead of stopping.
2. **Decisions before code,** so every instruction to the agent had a fixed reference.
3. **Bottom-up, checked for real:** the schema was tried against a real Postgres 18 container before any
   Go existed (an overlapping booking fails with `23P01`, editing the audit log is refused).
4. **Run it, don't only test it:** after each stage the stack was started, seeded and used, with curl as
   each demo user and, for the web client, in Chrome.

## What the agent produced (and was checked)

Handlers and SQL, the OpenAPI document, the seed generator, Docker and CI setup, the web client and its
styling, the agent loop and streaming, tests and fixtures, and first drafts of the documents, which I
reviewed. Tools around it: git-ai (set up before the first file), Docker Desktop, and Playwright driving
Chrome.

## Where the AI got it wrong

### 1. Race tests that passed with the protection removed (the important one)

The first concurrency tests looked right: ten requests released at once, all editing the same session
with the same version, expecting one success and nine "someone else changed it" errors. They passed.

**How it was caught:** a mutation check. The protection was deleted, first the version condition in
`UPDATE ... WHERE id = $1 AND version = $2`, then the row lock that stops two admins removing each
other, and the tests were run again. **They still passed.** The requests weren't really overlapping:
the gap between a read and its write is under a millisecond, so "simultaneous" requests ran one after
another. The tests would have passed against the very bug they were written to catch.

**The fix:** a test-only hook (`App.RaceHook`, nil in production) that holds every request between its
read and its write until all of them have arrived, forcing the overlap. With the protection removed
the tests now fail (`want 1x200 9x412, got map[200:10]`, `admins left = 0`); with it in place they
pass. Commit `2214cd9`.

**What I take from it:** a green concurrency test proves nothing until you've seen it go red.

### 2. A conflict error with nothing in it

A room clash should return *which* sessions are in the way, so the client can react. The first version
read them into a struct without database field tags and threw the error away (`_ =`). The result was
the right status code with an empty list, and no error anywhere. A test that looked inside the list
caught it. Fixed with the tags, an empty list instead of nothing, and logging instead of ignoring the
error.

### 3. Correct on test data, broken on real data (Track 3)

The agent loop cut every tool result to 12,000 bytes before handing it to the model. All the agent
tests passed, because their test event has four sessions. On the seeded "Spring Forward Summit" the
session list is about 40 KB, so the cut landed in the middle of the JSON. The planner couldn't read it,
fetched the schedule again, and kept going until it hit its step limit: a one-line request ended in
"budget exhausted".

**How it was caught:** by running a real request on the seeded stack and watching the live stream. The
log showed the same read three times in a row. No test would have shown it.
**The fix:** results for the model are cut down by whole items, keeping valid JSON and saying how many
were left out, with a regression test at 400 sessions. If the planner still can't read the schedule, it
stops and says so instead of looping.

Two more that only a real browser showed (both passed the type-checker and the unit tests):

- **Shared links opened 12 rows too early.** The position in the URL was taken from the first row the
  list had *drawn*, which includes 12 buffer rows above the screen. Caught by opening a copied link in a
  second browser and comparing the top row. Fixed by using the first *visible* row.
- **The assistant page crashed.** An effect written as a one-liner returned the result of
  `scrollIntoView`, which in current Chrome is a Promise; React then tried to call it as a clean-up
  function. Found by reproducing on the dev server to get a readable error; fixed by giving the effect a
  block body.

### 4. A race that only CI saw, and a first fix that was wrong

Late in the work, one CI run failed: the speaker double-booking race test got a **500** instead of a
409. Under load, Postgres had aborted one of the competing bookings with `deadlock detected`. With
`WITHOUT OVERLAPS`, each request writes its booking and then waits for the others' unfinished
overlapping bookings, so three requests can each wait on another.

**The first fix was wrong.** The AI's answer was to retry transactions that Postgres aborts as
deadlock victims. It has a test and looks right, but running the race test 40 times still failed:
the same requests form the same cycle again on every retry. **The real fix** makes competing bookings
of the same room or speaker take turns (a transaction-scoped advisory lock per room and speaker, in a
fixed order), so the first commits and the rest see a clean conflict. The constraint is still what
prevents double-booking; the lock only removes the deadlock. After that: 40 runs of each race test and
12 full runs under the race detector, no failures. The retry stayed as a safety net for other paths.

The same repeated runs found an older flaky test: a check that deep invitation pages use the index,
which failed whenever Postgres refreshed its statistics and, correctly, chose a full scan of the
near-empty test table. It now checks that the index *can* serve the query.

**Lesson:** a race test that passed once is not evidence. Run it many times, and don't trust a fix for
a race until the repeated run is clean.

### 5. Smaller ones

- Related data inside a write was loaded outside the transaction, so a new session's speakers came back
  empty. Caught reading the change; the loader now takes the transaction.
- The seed printed `invitations=49000` instead of 50,000: an early `continue` skipped one event's invitations.
- A lookup used `time.Time` as a map key; Go compares its time-zone pointer too, so values from two
  libraries never matched. Switched to the formatted local time.
- A test re-implemented `strings.Contains`.

## What I'd do differently

- Ask for the "show me it fails without the guard" check up front, with every concurrency test, instead
  of discovering the gap afterwards. For the agent's approval gate that was done from the start:
  sending a write before asking makes three tests fail.
- Treat tests with tiny fixtures as a first step only. Run against realistic data and open the UI in a
  real browser before calling anything done. Every Track 3 bug above passed the type-checker.
- Decide the track from the role before writing code. I first built toward the Backend track and only
  then confirmed the email assigns Fullstack; the backend work carried over, but the order cost time.

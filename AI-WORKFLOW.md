# AI workflow

## Tools

- **An AI coding agent** (a command-line agent working in this repository) wrote most of the code, tests
  and documents. I gave it the brief, made the decisions, and checked the results.
- **git-ai**, set up before the first file was written. Every commit carries a git note saying which
  lines the AI wrote (`git log --show-notes=ai`, `git ai stats`).
- **Docker Desktop** to run everything locally; **Chrome**, driven by Playwright, to check the web client.

## How I planned it

1. **Read the brief for what was unclear.** Is a speaker a user? Is an invitation the same as a
   membership? What should the second of two editors see? Where the brief didn't say, I picked an answer
   and wrote it down in TRADEOFFS.md rather than stopping.
2. **Decisions before code.** A short decision list came first (auth, how double-booking is prevented,
   how concurrent edits are detected, pagination, idempotency), so every later instruction had a fixed
   reference. The decisions that matter are now in TRADEOFFS.md and the three ADRs.
3. **Bottom-up, checking each layer for real.** The database schema was tried against a real
   Postgres 18 container before any Go existed: an overlapping booking fails with `23P01`, back-to-back
   bookings succeed, editing the audit log is refused.
4. **Foundation first, then the track.** The backend was built to the Backend track's bar (races,
   pagination, idempotency, audit). Track 3 came second, because a client can only recover well from a
   rejected change if the server rejects for the right reason and says why.
5. **Run it, don't just test it.** After each stage the stack was started, seeded, and used: with curl as
   each demo user, and for the web client in a real browser.

## What I drove and what I delegated

| I decided | The agent produced (then it was checked) |
|---|---|
| The track: Foundation + Fullstack, as my interview requires | Handlers, SQL, the OpenAPI document |
| Mechanisms: double-booking blocked by the database, version numbers for edits, cursor pagination, one-transaction idempotent invites, audit by trigger | Seed generator, Docker and CI setup |
| What "correct" means for DST: refuse a time that doesn't exist or happens twice, never guess | Web client code, styling, the generated artwork |
| That an agent write must wait for my approval on the server, not in the browser | Agent loop, offline planner, streaming |
| Scope: all of the domain in the UI (create, edit and delete events, sessions, rooms, people) and the redesign | Tests and their fixtures |
| What to leave out, and keeping the git history unchanged | Documentation drafts, which I reviewed |

The rule I held the work to: **a test only counts if it can fail.** Each guard had to be shown failing
with the guard removed, and each feature had to work against the seeded data, not only tiny fixtures.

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

### 4. Smaller ones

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

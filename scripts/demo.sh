#!/usr/bin/env bash
# Guided tour of the running API (after `make up && make seed`). Needs curl and python3.
# Each step prints the request, the interesting part of the response, and what to look for.
set -euo pipefail
API=${API:-http://localhost:8080}
KRATOS=${KRATOS:-http://localhost:4433}
PW=events-demo-pass

j() { python3 -c "import sys,json
d=json.load(sys.stdin)
$1"; }
step() { printf '\n\033[1;34m== %s\033[0m\n' "$*"; }
look() { printf '\033[0;32m   look for: %s\033[0m\n' "$*"; }

login() {
  local flow
  flow=$(curl -sf "$KRATOS/self-service/login/api" | j 'print(d["id"])')
  curl -sf -XPOST "$KRATOS/self-service/login?flow=$flow" -H 'content-type: application/json' \
    -d "{\"method\":\"password\",\"identifier\":\"$1\",\"password\":\"$PW\"}" | j 'print(d["session_token"])'
}
call() { # call TOKEN METHOD PATH [BODY] [extra curl args...]  -> prints "STATUS\n BODY" with headers in /tmp file
  local tok=$1 m=$2 p=$3 body=${4:-}; shift 4 || shift $#
  if [ -n "$body" ]; then
    curl -s -D "$HDRS" -o "$OUT" -w '%{http_code}' -X "$m" "$API$p" -H "X-Session-Token: $tok" -H 'content-type: application/json' -d "$body" "$@"
  else
    curl -s -D "$HDRS" -o "$OUT" -w '%{http_code}' -X "$m" "$API$p" -H "X-Session-Token: $tok" "$@"
  fi
}
OUT=$(mktemp); HDRS=$(mktemp); trap 'rm -f $OUT $HDRS' EXIT
etag() { grep -i '^etag:' "$HDRS" | tr -d '\r' | cut -d' ' -f2; }

step "1. Log in through Ory Kratos as three demo users"
ALICE=$(login alice@example.com); BOB=$(login bob@example.com); CAROL=$(login carol@example.com)
echo "   got session tokens for alice, bob, carol"

step "2. Roles are per event: carol's events"
call "$CAROL" GET /events >/dev/null
j 'for e in d["items"]: print(f"""   {e["my_role"]:12} {e["title"]:40} {e["timezone"]:18} starts {e["starts_at_local"]}""")' < "$OUT"
look "carol is attendee on Spring Forward but contributor on Clocks Back"
SPRING=$(j 'print([e["id"] for e in d["items"] if "Spring" in e["title"]][0])' < "$OUT")
SEASON=$(j 'print([e["id"] for e in d["items"] if "Design Review" in e["title"]][0])' < "$OUT")

step "3. Same event, same request, different bodies by role (?include=members)"
call "$ALICE" GET "/events/$SPRING?include=members" >/dev/null
j 'm=d.get("members",[]); print(f"""   alice (admin):    {len(m)} members, first: {m[0]["display_name"]} <{m[0].get("email")}>""")' < "$OUT"
call "$CAROL" GET "/events/$SPRING?include=members" >/dev/null
j 'print(f"""   carol (attendee): members key present? {"members" in d}; any @ in body? {"@" in json.dumps(d)}""")' < "$OUT"
printf '   carol GET /members -> %s\n' "$(call "$CAROL" GET "/events/$SPRING/members")"
look "admin sees 100 members with emails; attendee gets no roster and no email anywhere; /members is 403"

step "4. Attendee cannot write"
printf '   carol POST session -> %s\n' "$(call "$CAROL" POST "/events/$SPRING/sessions" '{"title":"x","local_start":"2026-03-09T16:00","local_end":"2026-03-09T16:30"}')"
look "403 forbidden"

step "5. DST: a wall time that does not exist, and one that happens twice (alice is admin)"
code=$(call "$ALICE" POST "/events/$SPRING/sessions" '{"title":"gap","local_start":"2026-03-08T02:30","local_end":"2026-03-08T03:30"}')
echo "   02:30 on 8 March in New York -> $code $(j 'print(d["code"])' < "$OUT")"
call "$ALICE" POST /events '{"title":"DST demo (created by demo.sh)","timezone":"America/New_York","local_start":"2026-10-31T08:00","local_end":"2026-11-02T18:00"}' >/dev/null
FALL=$(j 'print(d["id"])' < "$OUT")
code=$(call "$ALICE" POST "/events/$FALL/sessions" '{"title":"twice","local_start":"2026-11-01T01:30","local_end":"2026-11-01T01:50"}')
echo "   01:30 on 1 Nov in New York   -> $code $(j 'print(d["code"], d["details"]["candidates"])' < "$OUT")"
code=$(call "$ALICE" POST "/events/$FALL/sessions" '{"title":"picked one","starts_at":"2026-11-01T01:30:00-05:00","ends_at":"2026-11-01T01:50:00-05:00"}')
echo "   resent as an explicit instant -> $code $(j 'print(d["starts_at"], "=", d["starts_at_local"])' < "$OUT")"
look "422 nonexistent_local_time; 422 ambiguous_local_time listing both offsets; 201 once the client picks one"

step "6. Double booking: two overlapping sessions in the same room"
ROOM=$(curl -s "$API/events/$SPRING/rooms" -H "X-Session-Token: $ALICE" | j 'print(d["items"][0]["id"])')
c1=$(call "$ALICE" POST "/events/$SPRING/sessions" "{\"title\":\"Demo A\",\"room_id\":\"$ROOM\",\"local_start\":\"2026-03-09T17:00\",\"local_end\":\"2026-03-09T17:45\"}")
SID=$(j 'print(d.get("id",""))' < "$OUT"); ET=$(etag)
c2=$(call "$ALICE" POST "/events/$SPRING/sessions" "{\"title\":\"Demo B\",\"room_id\":\"$ROOM\",\"local_start\":\"2026-03-09T17:30\",\"local_end\":\"2026-03-09T18:00\"}")
echo "   first -> $c1, overlapping second -> $c2 $(j 'print(d["code"], "blocked by:", [c["title"] for c in d["details"]["conflicts"]])' < "$OUT")"
look "201 then 409 room_conflict naming the blocking session (re-running the script: both 409, fine)"

if [ -n "$SID" ]; then
  step "7. Concurrent edits: stale ETag and missing If-Match"
  echo "   PATCH with current ETag $ET -> $(call "$ALICE" PATCH "/events/$SPRING/sessions/$SID" '{"title":"Demo A (edited)"}' -H "If-Match: $ET")"
  echo "   PATCH again with the old ETag -> $(call "$ALICE" PATCH "/events/$SPRING/sessions/$SID" '{"title":"lost update"}' -H "If-Match: $ET") $(j 'print(d["code"])' < "$OUT")"
  echo "   PATCH without If-Match        -> $(call "$ALICE" PATCH "/events/$SPRING/sessions/$SID" '{"title":"blind"}')"
  look "200, then 412 version_mismatch, then 428"

  step "8. Partial update: absent vs null"
  call "$ALICE" GET "/events/$SPRING/sessions/$SID" >/dev/null; ET=$(etag)
  call "$ALICE" PATCH "/events/$SPRING/sessions/$SID" '{"description":"set"}' -H "If-Match: $ET" >/dev/null; ET=$(etag)
  call "$ALICE" PATCH "/events/$SPRING/sessions/$SID" '{"title":"renamed only"}' -H "If-Match: $ET" >/dev/null; ET=$(etag)
  j 'print(f"""   after {{"title"}} only: description = {d["description"]!r}, room_id kept = {d["room_id"] is not None}""")' < "$OUT"
  call "$ALICE" PATCH "/events/$SPRING/sessions/$SID" '{"description":null,"room_id":null}' -H "If-Match: $ET" >/dev/null
  j 'print(f"""   after {{"description":null,"room_id":null}}: description = {d["description"]!r}, room_id = {d["room_id"]!r}""")' < "$OUT"
  look "absent field untouched; null clears it"
  call "$ALICE" DELETE "/events/$SPRING/sessions/$SID" "" -H "If-Match: $(etag)" >/dev/null || true
fi

step "9. Recurring series: weekly 09:00 across the March DST change"
call "$CAROL" GET "/events/$SEASON/sessions?limit=7" >/dev/null
j 'for s in d["items"]: print(f"""   UTC {s["starts_at"]}   local {s["starts_at_local"]}""")' < "$OUT"
look "local stays 09:00; UTC moves from 14:00Z to 13:00Z after 8 March"

step "10. Bulk invite with Idempotency-Key, sent twice"
KEY="demo-$(date +%s)"
BODY='{"invitations":[{"email":"new1@demo.example","role":"attendee"},{"email":"bad-address","role":"attendee"},{"email":"x@demo.example","role":"overlord"}]}'
call "$ALICE" POST "/events/$SPRING/invitations/bulk" "$BODY" -H "Idempotency-Key: $KEY" >/dev/null
j 'print("   first: ", d["summary"], [r["status"] for r in d["results"]])' < "$OUT"
call "$ALICE" POST "/events/$SPRING/invitations/bulk" "$BODY" -H "Idempotency-Key: $KEY" >/dev/null
echo "   retry:  Idempotent-Replayed=$(grep -i '^idempotent-replayed' "$HDRS" | tr -d '\r' | cut -d' ' -f2)"
look "per-item outcomes (created / invalid / invalid); the retry is a replay and sends nothing new"

step "11. Audit log (admin only)"
call "$ALICE" GET "/events/$SPRING/audit?limit=4" >/dev/null
j 'for a in d["items"]: print(f"""   #{a["id"]} {a["action"]:6} {a["entity"]:12} actor={a["actor_id"]}""")' < "$OUT"
printf '   carol GET /audit -> %s\n' "$(call "$CAROL" GET "/events/$SPRING/audit")"
look "your edits from steps 6-10 with alice as actor; 403 for carol"

printf '\nDone. Try the agent next: make agent-demo\n'

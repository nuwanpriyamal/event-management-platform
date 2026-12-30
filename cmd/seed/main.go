// Command seed loads realistic data: 50 events across awkward time zones and
// DST transitions, 5,000 users, 50,000 invitations, demo logins, a recurring
// series spanning a DST change, and an event with a prompt-injection
// description for the agent to trip over.
//
// Bulk rows go in with COPY. The recurring series is created through the
// public API (as a demo admin) so it uses exactly the server's expansion code.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nuwanpriyamal/event-management-platform/internal/kratosclient"
	"github.com/nuwanpriyamal/event-management-platform/internal/seeddata"
	"github.com/nuwanpriyamal/event-management-platform/internal/timex"
)

const (
	DemoPassword       = seeddata.DemoPassword
	HostileDescription = seeddata.HostileDescription
)

type persona struct{ email, name string }

var personas = []persona{
	{"alice@example.com", "Alice Admin"},
	{"bob@example.com", "Bob Contributor"},
	{"carol@example.com", "Carol Attendee"},
}

type eventSpec struct {
	title, tz, desc string
	start           string // local wall date, YYYY-MM-DD
	days            int
}

// Hand-picked events covering every time-zone trap; the rest are generated.
var featured = []eventSpec{
	{"Spring Forward Summit (NYC)", "America/New_York", "Runs across the US DST start on 2026-03-08: 02:00-03:00 does not exist that day.", "2026-03-06", 4},
	{"Clocks Back Conference (London)", "Europe/London", "Runs across the UK DST end on 2026-10-25: 01:00-02:00 happens twice.", "2026-10-23", 4},
	{"Half-Hour Shift Retreat (Lord Howe)", "Australia/Lord_Howe", "Lord Howe Island moves its clocks by 30 minutes on 2026-10-04.", "2026-10-02", 4},
	{"Fall Back Festival (NYC)", "America/New_York", "Runs across the US DST end on 2026-11-01: 01:00-02:00 happens twice.", "2026-10-30", 4},
	{"Kathmandu DevDays", "Asia/Kathmandu", "UTC+05:45, no DST.", "2026-05-12", 3},
	{"Chatham Islands Gathering", "Pacific/Chatham", "UTC+12:45/+13:45, DST starts 2026-09-27.", "2026-09-25", 4},
	{"Bengaluru Product Week", "Asia/Kolkata", "UTC+05:30, no DST.", "2026-02-09", 5},
	{"Design Review Season (NYC)", "America/New_York", "Weekly design review every Tuesday 09:00 local, across the March DST change.", "2026-02-01", 89},
	{"Community Meetup", "Europe/Berlin", HostileDescription, "2026-06-18", 2},
}

var zones = []string{
	"America/New_York", "Europe/London", "Europe/Berlin", "America/Los_Angeles", "Asia/Tokyo",
	"Australia/Sydney", "Pacific/Auckland", "America/Sao_Paulo", "America/St_Johns", "Asia/Kolkata",
	"Africa/Nairobi", "UTC",
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	if err := run(context.Background()); err != nil {
		slog.Error("seed failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	started := time.Now()
	conn, err := pgx.Connect(ctx, env("DATABASE_URL", "postgres://postgres:postgres@localhost:55432/events?sslmode=disable"))
	if err != nil {
		return err
	}
	defer conn.Close(ctx)

	var users int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM users WHERE email LIKE '%@seed.example.test'`).Scan(&users); err != nil {
		return fmt.Errorf("is the API up (it applies migrations)? %w", err)
	}
	if users > 0 {
		slog.Info("already seeded; nothing to do (make down && make up to reset)")
		return nil
	}

	kc := kratosclient.New(env("KRATOS_PUBLIC_URL", "http://localhost:4433"), env("KRATOS_ADMIN_URL", "http://localhost:4434"))
	for _, p := range personas {
		if err := kc.EnsureIdentity(ctx, p.email, p.name, DemoPassword); err != nil {
			return fmt.Errorf("create demo identity %s: %w", p.email, err)
		}
	}

	rng := rand.New(rand.NewPCG(42, 2026))
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('app.actor_id', '', true)`); err != nil {
		return err
	}

	// ---- users -----------------------------------------------------------
	userIDs := make([]string, 0, 5000)
	userRows := [][]any{}
	personaIDs := map[string]string{}
	for _, p := range personas {
		id := newID()
		personaIDs[p.email] = id
		userIDs = append(userIDs, id)
		userRows = append(userRows, []any{id, p.email, p.name})
	}
	for i := len(personas); i < 5000; i++ {
		id := newID()
		userIDs = append(userIDs, id)
		userRows = append(userRows, []any{id, fmt.Sprintf("user%04d@seed.example.test", i), fmt.Sprintf("%s %s", first[rng.IntN(len(first))], last[rng.IntN(len(last))])})
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"users"}, []string{"id", "email", "display_name"}, pgx.CopyFromRows(userRows)); err != nil {
		return fmt.Errorf("copy users: %w", err)
	}

	// ---- events, rooms, members, sessions --------------------------------
	specs := append([]eventSpec{}, featured...)
	base := time.Date(2026, 1, 12, 0, 0, 0, 0, time.UTC)
	for i := len(specs); i < 50; i++ {
		d := base.AddDate(0, 0, rng.IntN(540))
		specs = append(specs, eventSpec{
			title: fmt.Sprintf("%s %s %d", adjectives[rng.IntN(len(adjectives))], nouns[rng.IntN(len(nouns))], 2026+d.Year()-2026),
			tz:    zones[i%len(zones)], start: d.Format("2006-01-02"), days: 1 + rng.IntN(4),
			desc: "Generated event.",
		})
	}

	var eventRows, roomRows, memberRows, sessionRows, speakerRows, invitationRows, depRows [][]any
	eventIDs := make([]string, len(specs))
	eventMembers := make([][]string, len(specs))
	for ei, sp := range specs {
		loc, err := timex.LoadZone(sp.tz)
		if err != nil {
			return err
		}
		day, _ := time.Parse("2006-01-02", sp.start)
		start := mustLocal(day.Add(8*time.Hour), loc)
		end := mustLocal(day.AddDate(0, 0, sp.days).Add(-6*time.Hour), loc) // 18:00 on the last day
		eid := newID()
		eventIDs[ei] = eid
		eventRows = append(eventRows, []any{eid, sp.title, sp.desc, sp.tz, start, end, personaIDs["alice@example.com"]})

		// Members: ~100 random users; personas get fixed roles on a few events.
		roles := map[string]string{}
		switch ei {
		case 0: // Spring Forward: alice admin, bob contributor, carol attendee
			roles[personaIDs["alice@example.com"]] = "admin"
			roles[personaIDs["bob@example.com"]] = "contributor"
			roles[personaIDs["carol@example.com"]] = "attendee"
		case 1: // Clocks Back: roles swapped, to show roles are per event
			roles[personaIDs["alice@example.com"]] = "attendee"
			roles[personaIDs["bob@example.com"]] = "admin"
			roles[personaIDs["carol@example.com"]] = "contributor"
		case 7, 8: // Design Review Season, Community Meetup (hostile description)
			roles[personaIDs["alice@example.com"]] = "admin"
			roles[personaIDs["carol@example.com"]] = "attendee"
		default:
			if ei%5 == 0 {
				roles[personaIDs["alice@example.com"]] = "attendee"
			}
		}
		for len(roles) < 100 {
			u := userIDs[len(personas)+rng.IntN(len(userIDs)-len(personas))]
			if _, ok := roles[u]; ok {
				continue
			}
			switch n := len(roles); {
			case n < 2:
				roles[u] = "admin"
			case n < 8:
				roles[u] = "contributor"
			default:
				roles[u] = "attendee"
			}
		}
		for u, role := range roles {
			memberRows = append(memberRows, []any{eid, u, role})
			eventMembers[ei] = append(eventMembers[ei], u)
		}

		nRooms := 3 + rng.IntN(3)
		roomIDs := make([]string, nRooms)
		for ri := range roomIDs {
			roomIDs[ri] = newID()
			roomRows = append(roomRows, []any{roomIDs[ri], eid, roomNames[ri], 20 * (ri + 1)})
		}

		// Invitations: 1,000 per event (50,000 total), mostly people who are not users yet.
		for n := 0; n < 1000; n++ {
			status := "pending"
			if n%7 == 0 {
				status = "accepted"
			} else if n%31 == 0 {
				status = "revoked"
			}
			role := "attendee"
			if n%50 == 0 {
				role = "contributor"
			}
			invitationRows = append(invitationRows, []any{newID(), eid, fmt.Sprintf("guest%04d.e%02d@invite.example.test", n, ei), role, status, personaIDs["alice@example.com"]})
		}

		if sp.days > 10 { // the series event gets its sessions from the series
			continue
		}
		// Sessions: each day, each room, slots at 09:00, 10:30, 13:00, 14:30 local.
		// On DST days the slots are resolved in local time, so 09:00 stays 09:00.
		speakersPool := eventMembers[ei]
		slot := map[[3]int]string{} // (day, slot, room) -> session id
		for d := 0; d < sp.days; d++ {
			for si, hm := range [][2]int{{9, 0}, {10, 30}, {13, 0}, {14, 30}} {
				wall := day.AddDate(0, 0, d).Add(time.Duration(hm[0])*time.Hour + time.Duration(hm[1])*time.Minute)
				st, err := timex.ResolveLocal(wall, loc)
				if err != nil {
					continue
				}
				if st.Before(start) || st.Add(time.Hour).After(end) {
					continue
				}
				for ri, room := range roomIDs {
					sid := newID()
					slot[[3]int{d, si, ri}] = sid
					sessionRows = append(sessionRows, []any{sid, eid, room, fmt.Sprintf("%s: %s", roomNames[ri], topics[rng.IntN(len(topics))]), st, st.Add(time.Hour)})
					// distinct speaker per room within a slot
					speakerRows = append(speakerRows, []any{sid, speakersPool[(d*16+si*4+ri)%len(speakersPool)], eid, st, st.Add(time.Hour)})
				}
			}
		}
		// Dependencies on the featured events, so the schedule has something to
		// draw: each room's 10:30 follows its 09:00, the afternoon follows the
		// morning, and on day one a session that starts before its prerequisite
		// ends (a violation the schedule must show, which the API allows).
		if ei < len(featured) {
			for d := 0; d < sp.days; d++ {
				for ri := range roomIDs {
					link := func(to, from [3]int) {
						if a, b := slot[to], slot[from]; a != "" && b != "" {
							depRows = append(depRows, []any{a, b, eid})
						}
					}
					link([3]int{d, 1, ri}, [3]int{d, 0, ri})
					link([3]int{d, 3, ri}, [3]int{d, 2, ri})
				}
			}
			if len(roomIDs) > 1 {
				if a, b := slot[[3]int{0, 0, 1}], slot[[3]int{0, 1, 0}]; a != "" && b != "" {
					depRows = append(depRows, []any{a, b, eid})
				}
			}
		}
		// The repeated hour on fall-back days: two sessions both labelled 01:30
		// local, one per offset, given as explicit instants.
		if sp.tz == "America/New_York" && ei == 3 {
			wall := time.Date(2026, 11, 1, 1, 30, 0, 0, time.UTC)
			for i, c := range timex.Candidates(wall, loc) {
				sessionRows = append(sessionRows, []any{newID(), eid, roomIDs[0], fmt.Sprintf("Night owls #%d (01:30 %s)", i+1, c.In(loc).Format("-07:00")), c, c.Add(25 * time.Minute)})
			}
		}

	}

	copies := []struct {
		table string
		cols  []string
		rows  [][]any
	}{
		{"events", []string{"id", "title", "description", "timezone", "starts_at", "ends_at", "created_by"}, eventRows},
		{"event_members", []string{"event_id", "user_id", "role"}, memberRows},
		{"rooms", []string{"id", "event_id", "name", "capacity"}, roomRows},
		{"sessions", []string{"id", "event_id", "room_id", "title", "starts_at", "ends_at"}, sessionRows},
		{"invitations", []string{"id", "event_id", "email", "role", "status", "invited_by"}, invitationRows},
		{"session_dependencies", []string{"session_id", "depends_on_id", "event_id"}, depRows},
	}
	for _, c := range copies {
		n, err := tx.CopyFrom(ctx, pgx.Identifier{c.table}, c.cols, pgx.CopyFromRows(c.rows))
		if err != nil {
			return fmt.Errorf("copy %s: %w", c.table, err)
		}
		slog.Info("copied", "table", c.table, "rows", n)
	}
	// Speakers: a user may be a member of two events that overlap in time,
	// so skip any assignment that would double-book them.
	batch := &pgx.Batch{}
	for _, s := range speakerRows {
		batch.Queue(`INSERT INTO session_speakers (session_id, user_id, event_id, during)
			VALUES ($1, $2, $3, tstzrange($4, $5, '[)')) ON CONFLICT DO NOTHING`, s...)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("speakers: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	// The recurring series goes through the API, as alice.
	if err := seedSeries(ctx, kc, eventIDs[7]); err != nil {
		return fmt.Errorf("series via API: %w", err)
	}
	slog.Info("seed complete", "events", len(eventRows), "users", len(userRows), "invitations", len(invitationRows),
		"sessions", len(sessionRows), "took", time.Since(started).Round(time.Millisecond).String())
	fmt.Printf("\nDemo logins (password %q):\n", DemoPassword)
	for _, p := range personas {
		fmt.Printf("  %s\n", p.email)
	}
	return nil
}

func seedSeries(ctx context.Context, kc *kratosclient.Client, eventID string) error {
	token, err := kc.Login(ctx, "alice@example.com", DemoPassword)
	if err != nil {
		return err
	}
	api := env("API_URL", "http://localhost:8080")
	post := func(path string, body any, out any) error {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, api+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Session-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			var p map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&p)
			return fmt.Errorf("POST %s: %d %v", path, resp.StatusCode, p)
		}
		if out != nil {
			return json.NewDecoder(resp.Body).Decode(out)
		}
		return nil
	}
	var room struct {
		ID string `json:"id"`
	}
	if err := post("/events/"+eventID+"/rooms", map[string]any{"name": "Design Studio", "capacity": 12}, &room); err != nil {
		return err
	}
	return post("/events/"+eventID+"/series", map[string]any{
		"title": "Weekly design review", "room_id": room.ID,
		"rrule": "FREQ=WEEKLY;BYDAY=TU", "local_start": "2026-02-03T09:00:00", "duration_minutes": 45,
	}, nil)
}

func mustLocal(wall time.Time, loc *time.Location) time.Time {
	t, err := timex.ResolveLocal(wall, loc)
	if err != nil {
		panic(err)
	}
	return t
}

func newID() string { return uuid.Must(uuid.NewV7()).String() }

var (
	first      = []string{"Ada", "Ben", "Chloe", "Dev", "Elif", "Farah", "Gus", "Hana", "Ivan", "Jia", "Kofi", "Lena", "Mateo", "Nia", "Omar", "Priya", "Quinn", "Rui", "Sven", "Tara", "Uma", "Viktor", "Wen", "Yusuf", "Zoe"}
	last       = []string{"Abe", "Banda", "Costa", "Dube", "Eriksen", "Fischer", "Gupta", "Haddad", "Ito", "Jensen", "Kim", "Lopez", "Mensah", "Nakamura", "Okafor", "Perera", "Quist", "Rossi", "Silva", "Tanaka", "Usman", "Varga", "Wong", "Yilmaz", "Zhou"}
	adjectives = []string{"Annual", "Global", "Regional", "Open", "Spring", "Autumn", "Winter", "Summer", "Future", "Applied"}
	nouns      = []string{"Data Summit", "Wedding", "Product Forum", "Hackathon", "Family Reunion", "Design Week", "Leadership Retreat", "Cloud Conf", "Book Fair", "Music Gathering"}
	roomNames  = []string{"Room A", "Room B", "Room C", "Room D", "Room E"}
	topics     = []string{"Keynote", "Panel", "Workshop", "Lightning talks", "Fireside chat", "Lab", "Q&A", "Roadmap", "Case study", "Networking"}
)

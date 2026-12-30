// Package timex converts between event-local wall-clock times and instants.
//
// The trap this package exists for: time.Date silently normalises a wall time
// that does not exist (inside a spring-forward gap) and silently picks one of
// two instants for a wall time that occurs twice (fall-back overlap). Either
// way a keynote lands an hour away from where the organiser put it and nobody
// is told. ResolveLocal refuses to guess.
package timex

import (
	"errors"
	"fmt"
	"sort"
	"time"
	_ "time/tzdata" // embed the zone database: results must not depend on the host
)

// LocalLayout is the wire format of an event-local wall time (no offset).
const LocalLayout = "2006-01-02T15:04:05"

// ErrNonexistent: the wall time falls in a DST gap.
var ErrNonexistent = errors.New("local time does not exist in this time zone (DST gap)")

// AmbiguousError: the wall time occurs twice (DST overlap). Candidates holds
// both instants so the client can pick one and resend it with an explicit offset.
type AmbiguousError struct {
	Local      time.Time
	Candidates []time.Time
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("local time %s is ambiguous: occurs at %s and %s",
		e.Local.Format(LocalLayout), e.Candidates[0].Format(time.RFC3339), e.Candidates[1].Format(time.RFC3339))
}

// LoadZone validates an IANA zone name. "Local" and "" are rejected because
// they mean "whatever the server's zone is", which is never what an event means.
func LoadZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("time zone is required (IANA name such as Europe/London)")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("unknown time zone %q", name)
	}
	return loc, nil
}

// ParseLocal parses a wall time without offset ("2026-03-08T02:30:00";
// seconds optional).
func ParseLocal(s string) (time.Time, error) {
	for _, layout := range []string{LocalLayout, "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid local time %q: want YYYY-MM-DDTHH:MM[:SS] without offset", s)
}

// ResolveLocal maps a wall time (its zone/offset fields are ignored) in loc to
// the unique instant it names. It returns ErrNonexistent for gap times and
// *AmbiguousError for overlap times.
func ResolveLocal(wall time.Time, loc *time.Location) (time.Time, error) {
	instants := Candidates(wall, loc)
	switch len(instants) {
	case 0:
		return time.Time{}, ErrNonexistent
	case 1:
		return instants[0], nil
	default:
		return time.Time{}, &AmbiguousError{Local: wall, Candidates: instants}
	}
}

// Candidates returns every instant whose wall-clock reading in loc equals wall.
// Zero means a gap, two means an overlap.
func Candidates(wall time.Time, loc *time.Location) []time.Time {
	naive := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), time.UTC)
	// Offsets in force around this wall time. No real zone changes offset
	// more than once within ±26h, so these cover every possibility.
	offsets := map[int]bool{}
	for _, d := range []time.Duration{-26 * time.Hour, 0, 26 * time.Hour} {
		_, off := naive.Add(d).In(loc).Zone()
		offsets[off] = true
	}
	var out []time.Time
	seen := map[int64]bool{}
	for off := range offsets {
		inst := naive.Add(-time.Duration(off) * time.Second)
		local := inst.In(loc)
		if sameWall(local, naive) && !seen[inst.UnixNano()] {
			seen[inst.UnixNano()] = true
			out = append(out, inst.UTC())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

func sameWall(a, b time.Time) bool {
	return a.Year() == b.Year() && a.Month() == b.Month() && a.Day() == b.Day() &&
		a.Hour() == b.Hour() && a.Minute() == b.Minute() && a.Second() == b.Second() &&
		a.Nanosecond() == b.Nanosecond()
}

// FormatLocal renders an instant as event-local RFC 3339 with the offset in
// force at that instant, e.g. 2026-03-08T03:30:00-04:00.
func FormatLocal(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(time.RFC3339)
}

package timex

import (
	"errors"
	"testing"
	"time"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := LoadZone(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestResolveLocal(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	london := mustZone(t, "Europe/London")
	lordHowe := mustZone(t, "Australia/Lord_Howe") // 30-minute DST shift
	kolkata := mustZone(t, "Asia/Kolkata")         // +05:30, no DST

	cases := []struct {
		name    string
		loc     *time.Location
		wall    string
		want    string // RFC3339 UTC, empty when an error is expected
		wantErr string // "gap" or "ambiguous"
	}{
		{"ordinary NY", ny, "2026-06-01T09:00:00", "2026-06-01T13:00:00Z", ""},
		{"NY spring-forward gap", ny, "2026-03-08T02:30:00", "", "gap"},
		{"NY just after gap", ny, "2026-03-08T03:00:00", "2026-03-08T07:00:00Z", ""},
		{"NY fall-back overlap", ny, "2026-11-01T01:30:00", "", "ambiguous"},
		{"London BST start gap", london, "2026-03-29T01:15:00", "", "gap"},
		{"London BST end overlap", london, "2026-10-25T01:30:00", "", "ambiguous"},
		{"Lord Howe half-hour gap", lordHowe, "2026-10-04T02:15:00", "", "gap"},
		{"Lord Howe outside gap", lordHowe, "2026-10-04T02:30:00", "2026-10-03T15:30:00Z", ""},
		{"Kolkata half-hour offset", kolkata, "2026-01-10T09:00:00", "2026-01-10T03:30:00Z", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wall, err := ParseLocal(tc.wall)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ResolveLocal(wall, tc.loc)
			switch tc.wantErr {
			case "gap":
				if !errors.Is(err, ErrNonexistent) {
					t.Fatalf("want gap error, got %v %v", got, err)
				}
			case "ambiguous":
				var amb *AmbiguousError
				if !errors.As(err, &amb) || len(amb.Candidates) != 2 {
					t.Fatalf("want ambiguous error with 2 candidates, got %v %v", got, err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if s := got.Format(time.RFC3339); s != tc.want {
					t.Fatalf("got %s want %s", s, tc.want)
				}
			}
		})
	}
}

// Documents the bug the resolver prevents: time.Date accepts a gap time and
// hands back an instant one hour off, with no error.
func TestTimeDateSilentlyNormalisesGap(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	got := time.Date(2026, 3, 8, 2, 30, 0, 0, ny)
	if got.Hour() == 2 {
		t.Fatal("expected time.Date to shift the nonexistent 02:30")
	}
}

func TestLoadZoneRejectsLocal(t *testing.T) {
	for _, z := range []string{"", "Local", "Mars/Olympus"} {
		if _, err := LoadZone(z); err == nil {
			t.Fatalf("zone %q accepted", z)
		}
	}
}

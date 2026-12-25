package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestNewStamp(t *testing.T) {
	t.Parallel()
	at := time.Date(2027, 1, 12, 16, 0, 0, 0, time.UTC)
	for name, want := range map[string]string{
		"Europe/Paris": "17:00 Paris", "Asia/Tokyo": "Wed 01:00 Tokyo", "America/New_York": "11:00 New York", "UTC": "", "Etc/UTC": "",
	} {
		got := newStamp(at, zone(t, name))
		if got.UTC != "16:00" || got.Local != want || got.Day() != "Tue 12 Jan" {
			t.Errorf("%s: %q, %q on %q; want 16:00, %q on Tue 12 Jan", name, got.UTC, got.Local, got.Day(), want)
		}
	}
}

func TestWallClock(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ zone, day, clock, want string }{
		{"Europe/Paris", "2027-01-12", "14:00", "2027-01-12T13:00:00Z"},
		{"UTC", "2027-01-12", "14:00", "2027-01-12T14:00:00Z"},
		{"Europe/Paris", "2027-10-31", "02:30", "2027-10-31T00:30:00Z"},        // happens twice
		{"Australia/Lord_Howe", "2027-04-04", "01:45", "2027-04-03T14:45:00Z"}, // twice, half an hour apart
	} {
		got, err := wallClock(tc.day, tc.clock, zone(t, tc.zone))
		if err != nil || got.Format(time.RFC3339) != tc.want {
			t.Errorf("wallClock(%s, %s, %s) = %v, %v; want %s", tc.day, tc.clock, tc.zone, got, err, tc.want)
		}
	}
	if _, err := wallClock("2027-03-28", "02:30", zone(t, "Europe/Paris")); !errors.Is(err, errSkippedTime) {
		t.Errorf("a skipped time: error = %v, want errSkippedTime", err)
	}
	for _, bad := range [][2]string{{"2027-02-30", "14:00"}, {"x", "14:00"}, {"2027-01-12", "25:00"}, {"2027-01-12", ""}} {
		if _, err := wallClock(bad[0], bad[1], time.UTC); err == nil {
			t.Errorf("wallClock(%q, %q) accepted", bad[0], bad[1])
		}
	}
}

func TestViewerZone(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{
		"Asia/Tokyo": "Asia/Tokyo", "": "UTC", "Local": "UTC", "../etc/passwd": "UTC", "Nope/Nope": "UTC",
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "tz", Value: value})
		if got := viewerZone(r).String(); got != want {
			t.Errorf("viewerZone(%q) = %s, want %s", value, got, want)
		}
	}
	if got := viewerZone(httptest.NewRequest(http.MethodGet, "/", nil)); got != time.UTC {
		t.Errorf("viewerZone without a cookie = %s, want UTC", got)
	}
}

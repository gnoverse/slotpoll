package web

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

// stamp is an instant shown in UTC and in the viewer's timezone.
type stamp struct {
	At    time.Time // in UTC
	UTC   string    // like "16:00"
	Local string    // like "17:00 Paris", with the weekday if the date differs; empty for a viewer in UTC
}

func newStamp(t time.Time, loc *time.Location) stamp {
	s := stamp{At: t.UTC()}
	s.UTC = s.At.Format("15:04")
	if isUTC(loc) {
		return s
	}
	local, layout := t.In(loc), "15:04"
	if local.YearDay() != s.At.YearDay() {
		layout = "Mon 15:04"
	}
	s.Local = local.Format(layout) + " " + city(loc)
	return s
}

// Day returns the UTC date, like "Tue 12 Jan".
func (s stamp) Day() string { return s.At.Format("Mon 2 Jan") }

// String returns the whole stamp, like "Tue 12 Jan, 16:00 UTC (17:00 Paris)".
func (s stamp) String() string {
	text := s.Day() + ", " + s.UTC + " UTC"
	if s.Local != "" {
		text += " (" + s.Local + ")"
	}
	return text
}

func isUTC(loc *time.Location) bool {
	return loc.String() == "UTC" || loc.String() == "Etc/UTC"
}

func city(loc *time.Location) string {
	name := loc.String()
	return strings.ReplaceAll(name[strings.LastIndex(name, "/")+1:], "_", " ")
}

// viewerZone returns the timezone in the "tz" cookie, or UTC when it is absent
// or invalid.
func viewerZone(r *http.Request) *time.Location {
	cookie, err := r.Cookie("tz")
	if err != nil {
		return time.UTC
	}
	loc, err := loadZone(cookie.Value)
	if err != nil {
		return time.UTC
	}
	return loc
}

// loadZone returns a timezone by name. It refuses "Local", the server's own
// timezone, which means nothing to a viewer.
func loadZone(name string) (*time.Location, error) {
	if name == "Local" {
		return nil, errors.New("not a timezone name")
	}
	return time.LoadLocation(name)
}

// errSkippedTime reports a time that clocks jump over.
var errSkippedTime = errors.New("this time does not exist on that day: clocks move forward")

// wallClock returns the instant at which clocks in loc show a time on a day,
// given like "2027-01-12" and "14:00". A time shown twice, when clocks move
// back, means the first one.
func wallClock(day, clock string, loc *time.Location) (time.Time, error) {
	want, err := time.Parse("2006-01-02 15:04", day+" "+clock)
	if err != nil {
		return time.Time{}, err
	}
	same := func(t time.Time) bool {
		return t.Day() == want.Day() && t.Hour() == want.Hour() && t.Minute() == want.Minute()
	}
	t := time.Date(want.Year(), want.Month(), want.Day(), want.Hour(), want.Minute(), 0, 0, loc)
	if !same(t) {
		return time.Time{}, errSkippedTime
	}
	// time.Date does not say which of two occurrences it returns. Clocks move
	// back by two hours at most.
	for _, back := range []time.Duration{2 * time.Hour, time.Hour, 30 * time.Minute} {
		if earlier := t.Add(-back); same(earlier) {
			return earlier.UTC(), nil
		}
	}
	return t.UTC(), nil
}

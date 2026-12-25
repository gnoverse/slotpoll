package web

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestReadSlots(t *testing.T) {
	t.Parallel()
	at := func(day, hour int) time.Time { return time.Date(2027, 1, day, hour, 0, 0, 0, time.UTC) }
	grid := url.Values{"zone": {"Europe/Paris"}, "day": {"2027-01-13", "2027-01-12"}, "time": {"16:00", "14:00"}}
	with := func(name string, values ...string) url.Values {
		form := url.Values{name: values}
		for k, v := range grid {
			form[k] = v
		}
		return form
	}
	for name, tc := range map[string]struct {
		form url.Values
		want []time.Time
	}{
		"every time on every day": {grid, []time.Time{at(12, 13), at(12, 15), at(13, 13), at(13, 15)}},
		"one dropped":             {with("drop", "2027-01-12|14:00"), []time.Time{at(12, 15), at(13, 13), at(13, 15)}},
		"kept and picked once":    {with("keep", "2027-01-12T13:00:00Z", "2027-02-01T08:00:00Z"), []time.Time{at(12, 13), at(12, 15), at(13, 13), at(13, 15), at(32, 8)}},
		"kept one dropped":        {url.Values{"keep": {"2027-01-12T13:00:00Z"}, "drop": {"2027-01-12T13:00:00Z"}}, nil},
		"nothing":                 {url.Values{}, nil},
	} {
		got, problems := readSlots(tc.form)
		if diff := cmp.Diff(tc.want, got); diff != "" || len(problems) != 0 {
			t.Errorf("%s: problems %q, slots (-want +got):\n%s", name, problems, diff)
		}
	}
}

func TestReadSlotsProblems(t *testing.T) {
	t.Parallel()
	many := url.Values{"zone": {"UTC"}}
	for i := range 201 {
		many.Add("day", "2027-01-12")
		many.Add("time", fmt.Sprintf("%02d:%02d", i/60, i%60))
	}
	flood := url.Values{"zone": {"UTC"}}
	for i := range 20000 {
		flood.Add("day", time.Date(2027, 1, i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
		flood.Add("time", fmt.Sprintf("%02d:%02d", i/60%24, i%60))
	}
	for name, tc := range map[string]struct {
		form url.Values
		want string
	}{
		"skipped time": {url.Values{"zone": {"Europe/Paris"}, "day": {"2027-03-28"}, "time": {"02:30"}}, "Sun 28 Mar at 02:30"},
		"bad day":      {url.Values{"zone": {"UTC"}, "day": {"2027-02-30"}, "time": {"02:30"}}, "2027-02-30"},
		"bad zone":     {url.Values{"zone": {"Nope"}, "day": {"2027-02-20"}, "time": {"02:30"}}, "Nope"},
		"bad kept":     {url.Values{"keep": {"yesterday"}}, "yesterday"},
		"too many":     {many, "at most 200 slots"},
		"far too many": {flood, "at most 200 slots"},
	} {
		if _, problems := readSlots(tc.form); len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
			t.Errorf("%s: problems = %q, want one with %q", name, problems, tc.want)
		}
	}
}

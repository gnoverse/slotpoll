package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"slotpoll/internal/poll"
)

// slotPicker is the state of the slot picker, as its fields are sent.
type slotPicker struct {
	Zone string   // of the times
	Days []string // like "2027-01-12"
	// Times apply to every day; they are like "14:00".
	Times []string
	// Keep holds the slots a poll already has, in RFC 3339.
	Keep []string
	// Drop holds the slots removed one by one: "2027-01-12|14:00" or a Keep value.
	Drop []string
}

func pickerOf(form url.Values) slotPicker {
	return slotPicker{Zone: form.Get("zone"), Days: distinct(form["day"]), Times: distinct(form["time"]), Keep: distinct(form["keep"]), Drop: form["drop"]}
}

func distinct(values []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(values)))
}

// Zones returns the timezones an admin can enter times in.
func (p slotPicker) Zones(viewer string) []string {
	zones := []string{"UTC"}
	for _, zone := range []string{viewer, p.Zone} {
		if zone != "" && !slices.Contains(zones, zone) {
			zones = append(zones, zone)
		}
	}
	return zones
}

// pickedSlot is an instant and the picker entries it comes from. Dropping all
// of them removes it.
type pickedSlot struct {
	At      time.Time
	Entries []string
}

// read returns the picked slots by time, with one message per refused entry.
func (p slotPicker) read() (slots []pickedSlot, problems []string) {
	tooMany := fmt.Sprintf("A poll holds at most %d slots. Remove some days or times.", poll.MaxSlots)
	// Far more entries than slots allowed would take long to convert.
	if len(p.Days)*len(p.Times)+len(p.Keep) > 20*poll.MaxSlots {
		return nil, []string{tooMany}
	}
	dropped := map[string]bool{}
	for _, entry := range p.Drop {
		dropped[entry] = true
	}
	entries := map[time.Time][]string{}
	add := func(at time.Time, entry string) { entries[at] = append(entries[at], entry) }

	for _, entry := range p.Keep {
		at, err := time.Parse(time.RFC3339, entry)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%q is not a time.", entry))
		} else if !dropped[entry] {
			add(at.UTC(), entry)
		}
	}
	zone, err := loadZone(p.Zone)
	if err != nil {
		return nil, append(problems, fmt.Sprintf("%q is not a timezone.", p.Zone))
	}
	for _, day := range p.Days {
		for _, clock := range p.Times {
			entry := day + "|" + clock
			if dropped[entry] {
				continue
			}
			at, err := wallClock(day, clock, zone)
			if err != nil {
				problems = append(problems, slotProblem(day, clock, err))
				continue
			}
			add(at, entry)
		}
	}
	for at, from := range entries {
		slots = append(slots, pickedSlot{at, from})
	}
	slices.SortFunc(slots, func(a, b pickedSlot) int { return a.At.Compare(b.At) })
	if len(slots) > poll.MaxSlots {
		problems = append(problems, tooMany)
	}
	return slots, problems
}

func slotProblem(day, clock string, err error) string {
	if date, badDay := time.Parse(time.DateOnly, day); badDay == nil {
		day = date.Format("Mon 2 Jan")
	}
	return fmt.Sprintf("%s at %s cannot be used: %v.", day, clock, err)
}

// readSlots returns the instants chosen in a form, by time and without repeats,
// with one message per refused entry.
func readSlots(form url.Values) (slots []time.Time, problems []string) {
	picked, problems := pickerOf(form).read()
	for _, slot := range picked {
		slots = append(slots, slot.At)
	}
	return slots, problems
}

// slotList is the list of picked slots under the picker.
type slotList struct {
	Count    int
	Days     []slotDay
	Problems []string
}

type slotDay struct {
	Label string
	Slots []listedSlot
}

type listedSlot struct {
	Time stamp
	Drop string // the entries to drop to remove it, separated by spaces
}

func (p slotPicker) list(viewer *time.Location) slotList {
	picked, problems := p.read()
	list := slotList{Count: len(picked), Problems: problems}
	for _, slot := range picked {
		at := newStamp(slot.At, viewer)
		if n := len(list.Days); n == 0 || list.Days[n-1].Label != at.Day() {
			list.Days = append(list.Days, slotDay{Label: at.Day()})
		}
		day := &list.Days[len(list.Days)-1]
		day.Slots = append(day.Slots, listedSlot{at, strings.Join(slot.Entries, " ")})
	}
	return list
}

// listSlots serves the list again after the picker changed, so that times are
// converted in one place only.
func (s *server) listSlots(w http.ResponseWriter, r *http.Request) {
	if s.readForm(w, r) {
		s.renderPart(w, r, http.StatusOK, "admin_form.html", "slots", pickerOf(r.PostForm).list(viewerZone(r)))
	}
}

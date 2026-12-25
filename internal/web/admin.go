package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
	"slotpoll/internal/valset"
)

var networkLabels = map[poll.Network]string{poll.Mainnet: "Mainnet", poll.Onyx: "Onyx", poll.Custom: "Custom"}

// ---- List

type pollLine struct {
	ID, Title, Network                  string
	Answered, Validators, Enough, Slots int
	Closed                              bool
}

func (s *server) listPolls(w http.ResponseWriter, r *http.Request) {
	polls, err := s.Store.Polls(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var lines []pollLine
	for _, p := range polls {
		answered, silent := p.OrderedValidators()
		line := pollLine{
			ID: p.ID, Title: p.Title, Network: networkLabels[p.Network], Closed: p.Closed,
			Answered: len(answered), Validators: len(answered) + len(silent), Slots: len(p.Slots),
		}
		for _, slot := range p.Slots {
			if p.CountSlot(slot.ID).Enough() {
				line.Enough++
			}
		}
		lines = append(lines, line)
	}
	s.render(w, r, http.StatusOK, "admin_polls.html", struct {
		Notice string
		Polls  []pollLine
	}{notices[r.URL.Query().Get("notice")], lines})
}

// ---- Create and edit

// pollForm is the page that creates a poll or edits its title and slots.
type pollForm struct {
	ID       string // empty for a new poll
	Seen     string // version of the poll edited
	Unsaved  bool   // the form holds refused changes
	Title    string
	Network  poll.Network
	Networks []networkChoice
	Rows     []customRow
	Password string
	Picker   slotPicker
	Zones    []string
	List     slotList
	Problems []string
}

type networkChoice struct {
	Network     poll.Network
	Label, Info string
}

// customRow is one line of a custom valset, as typed.
type customRow struct{ ID, Moniker, Power string }

func formFrom(form url.Values) pollForm {
	return pollForm{
		Seen: form.Get("seen"), Unsaved: true, Title: form.Get("title"), Network: poll.Network(form.Get("network")), Password: form.Get("password"),
		Rows: readRows(form), Picker: pickerOf(form),
	}
}

func (s *server) renderPollForm(w http.ResponseWriter, r *http.Request, status int, form pollForm) {
	form.Zones = form.Picker.Zones(viewerZone(r).String())
	form.List = form.Picker.list(viewerZone(r))
	// The list shows its own problems.
	form.Problems = slices.DeleteFunc(form.Problems, func(p string) bool { return slices.Contains(form.List.Problems, p) })
	if form.ID == "" {
		form.Networks = s.describeNetworks(r.Context())
	}
	s.render(w, r, status, "admin_form.html", form)
}

// describeNetworks reads each network's valset, for information.
func (s *server) describeNetworks(ctx context.Context) []networkChoice {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	choices := []networkChoice{{Network: poll.Mainnet}, {Network: poll.Onyx}}
	var wg sync.WaitGroup
	for i := range choices {
		wg.Go(func() {
			c := &choices[i]
			c.Label = networkLabels[c.Network]
			snapshot, err := valset.Fetch(ctx, s.HTTPClient, s.Networks[c.Network])
			if err != nil {
				c.Info = fmt.Sprintf("The valset cannot be read at the moment: %v.", err)
				return
			}
			c.Info = describeValset(snapshot.Validators) + " An upgrade needs " + fmt.Sprint(poll.Threshold(totalPower(snapshot.Validators))) + "."
		})
	}
	wg.Wait()
	return choices
}

func describeValset(active []poll.Validator) string {
	return fmt.Sprintf("%s, %d voting power.", plural(len(active), "validator"), totalPower(active))
}

func totalPower(vals []poll.Validator) (total int64) {
	for _, v := range vals {
		total += v.Power
	}
	return total
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (s *server) newPoll(w http.ResponseWriter, r *http.Request) {
	s.renderPollForm(w, r, http.StatusOK, pollForm{Network: poll.Mainnet, Picker: slotPicker{Zone: "UTC"}})
}

func (s *server) createPoll(w http.ResponseWriter, r *http.Request) {
	if !s.readForm(w, r) {
		return
	}
	form := formFrom(r.PostForm)
	slots, problems := readSlots(r.PostForm)
	n := store.NewPoll{Title: strings.TrimSpace(form.Title), Network: form.Network, Slots: slots}
	problems = append(problems, checkDetails(n.Title, slots, nil)...)

	hash, err := hashChosen(form.Password)
	if err != nil {
		problems = append(problems, problemText(err))
	}
	n.PasswordHash = hash

	switch form.Network {
	case poll.Custom:
		n.Validators, err = customValset(form.Rows)
	case poll.Mainnet, poll.Onyx:
		var snapshot valset.Snapshot
		snapshot, err = valset.Fetch(r.Context(), s.HTTPClient, s.Networks[form.Network])
		n.Validators, n.Chain, n.Height = snapshot.Validators, snapshot.Chain, snapshot.Height
	default:
		err = errors.New("choose a valset")
	}
	if err != nil {
		problems = append(problems, problemText(err))
	}
	if len(problems) > 0 {
		form.Problems = problems
		s.renderPollForm(w, r, http.StatusUnprocessableEntity, form)
		return
	}
	id, err := s.Store.CreatePoll(r.Context(), n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirectToManage(w, r, id, "created")
}

// hashChosen hashes a password, or returns an empty hash for no password.
func hashChosen(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	return auth.HashPassword(password)
}

// problemText turns an error into a sentence.
func problemText(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

// checkDetails returns what is wrong with a title and slots. Slots the poll
// already has may be in the past.
func checkDetails(title string, slots []time.Time, existing []poll.Slot) (problems []string) {
	if title == "" {
		problems = append(problems, "Give the poll a title.")
	}
	if utf8.RuneCountInString(title) > poll.MaxTitle {
		problems = append(problems, fmt.Sprintf("Shorten the title to %d characters.", poll.MaxTitle))
	}
	if len(slots) == 0 {
		problems = append(problems, "Pick at least one day and one time.")
	}
	for _, at := range slots {
		known := slices.ContainsFunc(existing, func(slot poll.Slot) bool { return slot.At.Equal(at) })
		if !known && !at.After(time.Now()) {
			problems = append(problems, newStamp(at, time.UTC).String()+" is in the past.")
		}
	}
	return problems
}

// ---- Custom valsets

// readRows returns the rows of a custom valset, without the blank ones.
func readRows(form url.Values) (rows []customRow) {
	ids, names, powers := form["validator"], form["moniker"], form["power"]
	for i := range min(len(ids), len(names), len(powers)) {
		if row := (customRow{ids[i], names[i], powers[i]}); strings.TrimSpace(row.Moniker+row.Power) != "" {
			rows = append(rows, row)
		}
	}
	return rows
}

func customValset(rows []customRow) ([]poll.Validator, error) {
	var vals []poll.Validator
	for _, row := range rows {
		moniker := strings.TrimSpace(row.Moniker)
		power, err := strconv.ParseInt(strings.TrimSpace(row.Power), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("the voting power of %q must be a whole number", moniker)
		}
		vals = append(vals, poll.Validator{ID: parseID(row.ID), Moniker: moniker, Power: power, Active: true})
	}
	return vals, valset.CheckCustom(vals)
}

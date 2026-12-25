package web

import (
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

// dayIn returns the UTC date some days from today.
func dayIn(days int) string { return time.Now().UTC().AddDate(0, 0, days).Format(time.DateOnly) }

// newPollForm is a valid creation form, with some fields replaced.
func newPollForm(changes url.Values) url.Values {
	form := url.Values{
		"title": {"Mainnet upgrade"}, "network": {"mainnet"}, "password": {""},
		"zone": {"UTC"}, "day": {dayIn(2), dayIn(3)}, "time": {"14:00", "16:00"}, "drop": {dayIn(3) + "|16:00"},
	}
	maps.Copy(form, changes)
	return form
}

// created posts a creation form and returns the stored poll.
func (a *testApp) created(t *testing.T, form url.Values) poll.Poll {
	t.Helper()
	r := a.browser(t).post("/admin/polls", form)
	id, ok := strings.CutPrefix(r.Header.Get("Location"), "/admin/polls/")
	if r.StatusCode != http.StatusSeeOther || !ok {
		t.Fatalf("status %d, location %q; body:\n%s", r.StatusCode, r.Header.Get("Location"), r.body)
	}
	id, _, _ = strings.Cut(id, "?")
	return a.poll(t, id)
}

func TestCreatePollMainnet(t *testing.T) {
	t.Parallel()
	p := newTestApp(t).created(t, newPollForm(url.Values{"password": {"right"}}))
	if len(p.Validators) != 17 || p.Chain == "" || p.Height != "2533219" || p.Title != "Mainnet upgrade" || p.Network != poll.Mainnet {
		t.Errorf("poll = %+v", p)
	}
	if !auth.CheckPassword(p.PasswordHash, "right") {
		t.Error("the password does not open the poll")
	}
	var got []string
	for _, s := range p.Slots {
		got = append(got, s.At.Format("2006-01-02 15:04"))
	}
	want := dayIn(2) + " 14:00," + dayIn(2) + " 16:00," + dayIn(3) + " 14:00"
	if strings.Join(got, ",") != want {
		t.Errorf("slots = %v, want %s", got, want)
	}
}

func TestCreatePollCustom(t *testing.T) {
	t.Parallel()
	p := newTestApp(t).created(t, newPollForm(url.Values{
		"network": {"custom"}, "validator": {"", "", ""}, "moniker": {" alice ", "", "bob"}, "power": {"40", "", "20"},
	}))
	if len(p.Validators) != 2 || p.Validators[0].Moniker != "alice" || p.Validators[0].Power != 40 || p.Validators[1].Moniker != "bob" || p.Validators[1].Power != 20 {
		t.Errorf("validators = %+v, want alice 40 and bob 20", p.Validators)
	}
	if p.PasswordHash != "" {
		t.Error("the poll has a password, want none")
	}
}

func TestCreatePollRefuses(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	app.gnockpit[poll.Onyx] = ""
	custom := func(moniker, power string) url.Values {
		return url.Values{"network": {"custom"}, "validator": {""}, "moniker": {moniker}, "power": {power}}
	}
	for name, tc := range map[string]struct {
		changes url.Values
		want    string
	}{
		"gnockpit down":    {url.Values{"network": {"onyx"}}, "gnockpit answered with HTTP status 502"},
		"blank title":      {url.Values{"title": {" "}}, "Give the poll a title"},
		"long title":       {url.Values{"title": {strings.Repeat("é", 121)}}, "120 characters"},
		"no slot":          {url.Values{"day": nil}, "Pick at least one"},
		"past slot":        {url.Values{"day": {dayIn(-1)}}, "is in the past"},
		"unknown network":  {url.Values{"network": {"testnet"}}, "Choose a valset"},
		"empty custom":     {custom("", ""), "no validator"},
		"custom no power":  {custom("alice", "0"), "voting power"},
		"custom bad power": {custom("alice", "1.5"), "whole number"},
		"long password":    {url.Values{"password": {strings.Repeat("x", 73)}}, "72"},
	} {
		t.Run(name, func(t *testing.T) {
			form := newPollForm(tc.changes)
			r := app.browser(t).post("/admin/polls", form)
			wantStatus(t, r, http.StatusUnprocessableEntity)
			wantText(t, r, tc.want, `value="16:00"`, `value="`+form.Get("title")+`"`)
			if m := form.Get("moniker"); m != "" {
				wantText(t, r, `value="`+m+`"`)
			}
		})
	}
	polls, err := app.store.Polls(t.Context())
	if err != nil || len(polls) != 0 {
		t.Errorf("%d polls stored, error %v; want none", len(polls), err)
	}
}

func TestNewPollPage(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	app.gnockpit[poll.Onyx] = ""
	r := app.browser(t).get("/admin/new")
	wantStatus(t, r, http.StatusOK)
	wantText(t, r, "17 validators, 620 voting power. An upgrade needs 414.", "gnockpit answered with HTTP status 502")
}

func TestSlotListForPicker(t *testing.T) {
	t.Parallel()
	c := newTestApp(t).browser(t)
	r := c.post("/admin/slots", url.Values{"zone": {"Europe/Paris"}, "day": {"2027-01-12", "2027-01-13"}, "time": {"14:00"}})
	wantStatus(t, r, http.StatusOK)
	wantText(t, r, "2 slots in this poll", "Tue 12 Jan", "13:00 UTC", `data-drop="2027-01-12|14:00"`)
	wantNoText(t, r, "<html")
}

func TestAdminList(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	wantText(t, c.get("/admin"), "No poll yet")
	p := app.createPoll(t, nil)
	app.answer(t, p, "Kai", "alpha", p.Slots[0].ID)
	app.answer(t, p, "Sam", "alpha")
	app.answer(t, p, "Lou", "Beta", p.Slots[0].ID)
	app.answer(t, p, "Lou", "gamma", p.Slots[0].ID)
	r := c.get("/admin")
	wantText(t, r, "Test upgrade", "/admin/polls/"+p.ID, "Mainnet", "3 of 4", "1 of 2", "Open")
	if err := app.store.SetClosed(t.Context(), p.ID, true); err != nil {
		t.Fatal(err)
	}
	wantText(t, c.get("/admin"), "Closed")
}

func TestAdminPagesEscape(t *testing.T) {
	t.Parallel()
	const attack = "<script>alert(1)</script>"
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) { n.Title, n.Validators[0].Moniker = attack, attack })
	app.answer(t, p, attack, attack)
	for _, path := range []string{"/admin", "/admin/polls/" + p.ID, "/admin/polls/" + p.ID + "/edit"} {
		wantNoText(t, app.browser(t).get(path), attack)
	}
}

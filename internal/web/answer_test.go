package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

// form reads the answer form of a poll page the way a browser would send it.
func form(t *testing.T, page response) url.Values {
	t.Helper()
	values := url.Values{}
	for _, tag := range regexp.MustCompile(`<input[^>]*form="answer"[^>]*>`).FindAllString(page.body, -1) {
		if strings.Contains(tag, `type="checkbox"`) && !strings.Contains(tag, " checked") {
			continue
		}
		values.Add(attribute(tag, "name"), attribute(tag, "value"))
	}
	if m := regexp.MustCompile(`<option value="(\d*)" selected`).FindStringSubmatch(page.body); m != nil {
		values.Set("validator", m[1])
	}
	if values.Get("token") == "" {
		t.Fatalf("no answer form in the page:\n%s", page.body)
	}
	return values
}

func attribute(tag, name string) string {
	m := regexp.MustCompile(` ` + name + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return m[1]
}

// fill returns the page's form with a name, a validator and Yes slots.
func fill(t *testing.T, page response, name string, validatorID int64, slots ...int64) url.Values {
	t.Helper()
	values := form(t, page)
	values.Set("name", name)
	values.Set("validator", fmt.Sprint(validatorID))
	values.Del("slot")
	for _, id := range slots {
		values.Add("slot", fmt.Sprint(id))
	}
	return values
}

func TestAnswerFlow(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	if first := form(t, c.get(path)); len(first["slot"]) != 0 || first.Get("name") != "" {
		t.Errorf("a new form holds %v, want every slot at No", first)
	}
	sent := fill(t, c.get(path), "Alex", idOf(t, p, "gamma"), p.Slots[1].ID)
	page := c.follow(c.post(path+"/answer", sent))
	wantText(t, page, "Your answer is saved", "Alex", app.url+path+"#edit="+sent.Get("token"))
	if got := form(t, c.get(path)); got.Encode() != sent.Encode() {
		t.Errorf("form after saving = %v, want %v", got, sent)
	}

	other := app.browser(t).get(path)
	wantText(t, other, "Alex")
	wantNoText(t, other, "#edit=", sent.Get("token"))
	if got := form(t, other); got.Get("name") != "" || len(got["slot"]) != 0 {
		t.Errorf("another browser's form = %v, want it empty", got)
	}
}

func TestSaveTwice(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	c := app.browser(t)
	sent := fill(t, c.get("/p/"+p.ID), "Alex", idOf(t, p, "gamma"), p.Slots[0].ID)
	for range 2 {
		wantStatus(t, c.post("/p/"+p.ID+"/answer", sent), http.StatusSeeOther)
	}
	if n := len(app.poll(t, p.ID).Answers); n != 1 {
		t.Errorf("%d answers, want 1", n)
	}
}

func TestEditLinkOnOtherBrowser(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	tokenA := app.answer(t, p, "Ada", "alpha", p.Slots[0].ID)
	c := app.browser(t)
	c.post(path+"/answer", fill(t, c.get(path), "Bo", idOf(t, p, "Beta"), p.Slots[1].ID))

	page := c.follow(c.post(path+"/edit-link", url.Values{"token": {tokenA}}))
	if got := form(t, page).Get("name"); got != "Ada" {
		t.Fatalf("form shows %q, want Ada", got)
	}
	c.post(path+"/answer", fill(t, page, "Ada", idOf(t, p, "alpha"), p.Slots[1].ID))
	got := app.poll(t, p.ID)
	if len(got.Answers) != 2 {
		t.Fatalf("%d answers, want 2", len(got.Answers))
	}
	ada, bo := got.Answers[0], got.Answers[1]
	if ada.Yes[p.Slots[0].ID] || !ada.Yes[p.Slots[1].ID] || bo.Name != "Bo" || !bo.Yes[p.Slots[1].ID] {
		t.Errorf("Ada = %+v, Bo = %+v; want Ada changed and Bo as saved", ada, bo)
	}
}

// A second tab opened before the first answer was saved must neither create a
// second answer nor replace the first one without saying so.
func TestSecondTab(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	first, second := c.get(path), c.get(path)
	c.post(path+"/answer", fill(t, first, "Ana", idOf(t, p, "alpha"), p.Slots[0].ID))
	token := c.cookie(p, "edit")

	r := c.post(path+"/answer", fill(t, second, "Ana B", idOf(t, p, "Beta"), p.Slots[1].ID))
	wantStatus(t, r, http.StatusUnprocessableEntity)
	wantText(t, r, "This browser already has an answer, as Ana for alpha. Save again to replace it")
	if a := app.poll(t, p.ID).Answers; len(a) != 1 || a[0].Name != "Ana" || !a[0].Yes[p.Slots[0].ID] || c.cookie(p, "edit") != token {
		t.Errorf("answers = %+v, want Ana's unchanged and still held", a)
	}
	again := form(t, r)
	if again.Get("name") != "Ana B" || again.Get("slot") != fmt.Sprint(p.Slots[1].ID) {
		t.Errorf("the form lost what was typed: %v", again)
	}
	wantStatus(t, c.post(path+"/answer", again), http.StatusSeeOther)
	if a := app.poll(t, p.ID).Answers; len(a) != 1 || a[0].Name != "Ana B" || !a[0].Yes[p.Slots[1].ID] {
		t.Errorf("answers = %+v, want Ana's replaced", a)
	}
}

func TestStaleDelete(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	c.post(path+"/answer", fill(t, c.get(path), "Bo", idOf(t, p, "Beta")))
	stale := form(t, c.get(path))
	renewed := auth.NewToken()
	if err := app.store.SetAnswerToken(t.Context(), p.ID, app.poll(t, p.ID).Answers[0].ID, auth.HashToken(renewed)); err != nil {
		t.Fatal(err)
	}
	c.post(path+"/edit-link", url.Values{"token": {renewed}})
	page := c.follow(c.post(path+"/answer/delete", stale))
	wantNoText(t, page, "Your answer is deleted")
	wantText(t, page, "Nothing was deleted")
	if n := len(app.poll(t, p.ID).Answers); n != 1 || c.cookie(p, "edit") != renewed {
		t.Errorf("%d answers, cookie kept: %v; want the answer and its cookie left", n, c.cookie(p, "edit") == renewed)
	}
}

func TestSlotsChangedAndRefused(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	sent := fill(t, c.get(path), " ", idOf(t, p, "alpha"), p.Slots[0].ID)
	if err := app.store.UpdateDetails(t.Context(), p.ID, p.Version(), p.Title, []time.Time{slot2, slot3}); err != nil {
		t.Fatal(err)
	}
	wantText(t, c.post(path+"/answer", sent), "Enter your name.", "The slots changed while you were answering.")
}

func TestFormAddressesLeadToPages(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	for from, to := range map[string]string{
		"/p/" + p.ID + "/answer":                   "/p/" + p.ID,
		"/p/" + p.ID + "/answer/delete":            "/p/" + p.ID,
		"/p/" + p.ID + "/password":                 "/p/" + p.ID,
		"/admin/polls":                             "/admin/new",
		"/admin/polls/" + p.ID + "/valset/check":   "/admin/polls/" + p.ID,
		"/admin/polls/" + p.ID + "/answers/1/link": "/admin/polls/" + p.ID,
	} {
		r := app.browser(t).get(from)
		if got := r.Header.Get("Location"); r.StatusCode != http.StatusSeeOther || got != to {
			t.Errorf("GET %s: status %d to %q, want a redirect to %s", from, r.StatusCode, got, to)
		}
	}
}

func TestEditLinkInvalid(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	c.post(path+"/answer", fill(t, c.get(path), "Bo", idOf(t, p, "Beta")))
	before := c.cookie(p, "edit")
	for _, token := range []string{"", "malformed", auth.NewToken()} {
		wantText(t, c.follow(c.post(path+"/edit-link", url.Values{"token": {token}})), "This private link no longer works. Ask the organiser for a new one.")
	}
	if got := c.cookie(p, "edit"); got != before || got == "" {
		t.Errorf("edit cookie = %q, want it kept as %q", got, before)
	}
}

func TestStaleCookie(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	old := fill(t, c.get(path), "Bo", idOf(t, p, "Beta"))
	c.post(path+"/answer", old)
	if err := app.store.DeleteAnswer(t.Context(), p.ID, app.poll(t, p.ID).Answers[0].ID); err != nil {
		t.Fatal(err)
	}
	page := c.get(path)
	wantStatus(t, page, http.StatusOK)
	if got := form(t, page); got.Get("name") != "" || got.Get("token") == old.Get("token") {
		t.Errorf("form = %v, want it empty with a new token", got)
	}
}

func TestSlotsChangedWhileAnswering(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	sent := fill(t, c.get(path), "Alex", idOf(t, p, "alpha"), p.Slots[0].ID, p.Slots[1].ID)
	if err := app.store.UpdateDetails(t.Context(), p.ID, app.poll(t, p.ID).Version(), p.Title, []time.Time{slot2, slot3}); err != nil {
		t.Fatal(err)
	}
	wantText(t, c.follow(c.post(path+"/answer", sent)), "The slots changed while you were answering. Check your answer.")
	if yes := app.poll(t, p.ID).Answers[0].Yes; len(yes) != 1 || !yes[p.Slots[1].ID] {
		t.Errorf("Yes slots = %v, want only %d", yes, p.Slots[1].ID)
	}
}

func TestAnswerRefused(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	app.answer(t, p, "alex", "gamma")
	stale := app.browser(t).get(path)
	vals := []poll.Validator{{Address: "g1a", Moniker: "alpha", Power: 60}, {Address: "g1c", Moniker: "gamma", Power: 20}}
	if err := app.store.UpdateValset(t.Context(), p.ID, app.poll(t, p.ID).Version(), "", "", vals); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		name      string
		validator int64
		want      string
	}{
		"blank name":      {"  ", idOf(t, p, "alpha"), "Enter your name"},
		"long name":       {strings.Repeat("é", 61), idOf(t, p, "alpha"), "60 characters"},
		"no validator":    {"Alex", 0, "Choose the validator you operate"},
		"name taken":      {"Alex", idOf(t, p, "gamma"), "Someone already answered as Alex for gamma. If that was you, open your private link."},
		"left the valset": {"Alex", idOf(t, p, "Beta"), "no longer in the valset"},
	} {
		sent := fill(t, stale, tc.name, tc.validator, p.Slots[1].ID)
		r := app.browser(t).post(path+"/answer", sent)
		wantStatus(t, r, http.StatusUnprocessableEntity)
		wantText(t, r, tc.want)
		if got := form(t, r); got.Get("name") != tc.name || got.Get("slot") != fmt.Sprint(p.Slots[1].ID) || got.Get("token") != sent.Get("token") {
			t.Errorf("%s: the form lost what was typed: %v", name, got)
		}
	}
	bad := fill(t, stale, "Alex", idOf(t, p, "alpha"))
	bad.Set("token", "chosen")
	wantStatus(t, app.browser(t).post(path+"/answer", bad), http.StatusBadRequest)
	if n := len(app.poll(t, p.ID).Answers); n != 1 {
		t.Errorf("%d answers, want only the first", n)
	}
}

func TestValidatorLeftValset(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	c.post(path+"/answer", fill(t, c.get(path), "Bo", idOf(t, p, "Beta")))
	if err := app.store.UpdateValset(t.Context(), p.ID, app.poll(t, p.ID).Version(), "", "", []poll.Validator{{Address: "g1a", Moniker: "alpha", Power: 60}}); err != nil {
		t.Fatal(err)
	}
	wantText(t, c.get(path), "Beta is no longer in the valset. Your answer does not count until you pick another validator.")
}

func TestClosedPoll(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	sent := fill(t, c.get(path), "Bo", idOf(t, p, "Beta"), p.Slots[0].ID)
	c.post(path+"/answer", sent)
	if err := app.store.SetClosed(t.Context(), p.ID, true); err != nil {
		t.Fatal(err)
	}
	page := c.get(path)
	wantText(t, page, "This poll is closed", "Bo", "40/150 (26.7%)")
	wantNoText(t, page, `form="answer"`, "#edit=")
	sent.Del("slot")
	for _, action := range []string{"/answer", "/answer/delete"} {
		wantStatus(t, c.post(path+action, sent), http.StatusConflict)
	}
	if a := app.poll(t, p.ID).Answers; len(a) != 1 || !a[0].Yes[p.Slots[0].ID] {
		t.Errorf("answers = %+v, want Bo's unchanged", a)
	}
}

func TestDeleteAnswer(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	path := "/p/" + p.ID
	c := app.browser(t)
	c.post(path+"/answer", fill(t, c.get(path), "Bo", idOf(t, p, "Beta")))
	page := c.follow(c.post(path+"/answer/delete", form(t, c.get(path))))
	wantText(t, page, "Your answer is deleted")
	if n := len(app.poll(t, p.ID).Answers); n != 0 || c.cookie(p, "edit") != "" {
		t.Errorf("%d answers and cookie %q left, want none", n, c.cookie(p, "edit"))
	}
}

func TestAnswerNeedsPassword(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) { n.PasswordHash = "x" })
	token := app.answer(t, p, "Ada", "alpha", p.Slots[0].ID)
	values := url.Values{"token": {token}, "name": {"Eve"}, "validator": {fmt.Sprint(idOf(t, p, "alpha"))}}
	for _, action := range []string{"/answer", "/answer/delete", "/edit-link"} {
		r := app.browser(t).post("/p/"+p.ID+action, values)
		wantStatus(t, r, http.StatusUnauthorized)
		wantText(t, r, "Nothing was saved")
		if len(r.Cookies()) != 0 {
			t.Errorf("%s set cookies %v", action, r.Cookies())
		}
	}
	if a := app.poll(t, p.ID).Answers; len(a) != 1 || a[0].Name != "Ada" {
		t.Errorf("answers = %+v, want Ada's unchanged", a)
	}
}

func TestPasswordKeepsEditLink(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	hash := hashed(t, "right")
	p := app.createPoll(t, func(n *store.NewPoll) { n.PasswordHash = hash })
	token := app.answer(t, p, "Ada", "alpha")
	c := app.browser(t)
	page := c.follow(c.post("/p/"+p.ID+"/password", url.Values{"password": {"right"}, "edit": {token}}))
	if got := form(t, page).Get("name"); got != "Ada" {
		t.Errorf("form shows %q, want Ada", got)
	}
}

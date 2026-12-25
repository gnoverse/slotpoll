package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

// formAt reads the form a page sends to an address, as a browser would.
func formAt(t *testing.T, page response, action string) url.Values {
	t.Helper()
	m := regexp.MustCompile(`(?s)<form[^>]* action="` + regexp.QuoteMeta(action) + `"[^>]*>.*?</form>`).FindString(page.body)
	if m == "" {
		t.Fatalf("no form for %s in:\n%s", action, page.body)
	}
	m = regexp.MustCompile(`(?s)<template.*?</template>`).ReplaceAllString(m, "")
	values := url.Values{}
	for _, tag := range regexp.MustCompile(`<input[^>]*>`).FindAllString(m, -1) {
		if name := attribute(tag, "name"); name != "" && (!strings.Contains(tag, `type="radio"`) || strings.Contains(tag, " checked")) {
			values.Add(name, html.UnescapeString(attribute(tag, "value")))
		}
	}
	return values
}

// changeMainnet edits the validators gnockpit serves for Mainnet.
func (a *testApp) changeMainnet(t *testing.T, change func([]map[string]any) []map[string]any) {
	t.Helper()
	var status map[string]json.RawMessage
	var validators []map[string]any
	if err := json.Unmarshal([]byte(a.gnockpit[poll.Mainnet]), &status); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(status["validators"], &validators); err != nil {
		t.Fatal(err)
	}
	var err error
	if status["validators"], err = json.Marshal(change(validators)); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	a.gnockpit[poll.Mainnet] = string(body)
}

func monikers(p poll.Poll) (active []string) {
	for _, v := range p.Validators {
		if v.Active {
			active = append(active, fmt.Sprint(v.Moniker, " ", v.Power))
		}
	}
	return active
}

func TestValsetUpdate(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.created(t, newPollForm(nil))
	path := "/admin/polls/" + p.ID
	app.answer(t, p, "Kai", "UTSA", p.Slots[0].ID)
	app.answer(t, p, "Kai", "Cumulo", p.Slots[0].ID)
	wantText(t, c.post(path+"/valset/check", nil), "No changes")

	app.changeMainnet(t, func(vals []map[string]any) []map[string]any {
		vals = slices.DeleteFunc(vals, func(v map[string]any) bool { return v["name"] == "UTSA" })
		for _, v := range vals {
			switch v["name"] {
			case "Cumulo":
				v["voting_power"] = "60"
			case "moul":
				v["name"] = "moul-2"
			}
		}
		return append(vals, map[string]any{"address": "g1new", "name": "NewValidator", "voting_power": "20"})
	})
	before := app.poll(t, p.ID)
	page := c.post(path+"/valset/check", nil)
	wantText(t, page, "NewValidator, 20 voting power", "UTSA, 20 voting power. Its 1 operator's answer stops counting.",
		"moul is now moul-2", "Cumulo, from 20 to 60", "From 620 to 660. An upgrade needs 441 instead of 414.")
	if got := app.poll(t, p.ID); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Error("checking for changes changed the poll")
	}

	confirm := formAt(t, page, path+"/valset")
	app.changeMainnet(t, func(vals []map[string]any) []map[string]any {
		vals[0]["voting_power"] = "21"
		return vals
	})
	again := c.post(path+"/valset", confirm)
	wantText(t, again, "changed again", "to 21")
	if got := app.poll(t, p.ID); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Error("changes that were not shown were applied")
	}
	wantText(t, c.follow(c.post(path+"/valset", formAt(t, again, path+"/valset"))), "The valset is updated")
	after := app.poll(t, p.ID)
	if got := monikers(after); !slices.Contains(got, "NewValidator 20") || !slices.Contains(got, "moul-2 60") || slices.Contains(got, "UTSA 20") {
		t.Errorf("valset = %v", got)
	}
	if len(after.Answers) != 2 {
		t.Errorf("%d answers left, want both", len(after.Answers))
	}
	wantText(t, c.get(path), "Not counted")

	app.gnockpit[poll.Mainnet] = ""
	for _, action := range []string{"/valset/check", "/valset"} {
		wantText(t, c.post(path+action, confirm), "answered with HTTP status 502")
	}
	if got := app.poll(t, p.ID); fmt.Sprint(got) != fmt.Sprint(after) {
		t.Error("a failed check changed the poll")
	}
}

func TestCustomValsetEdit(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.created(t, newPollForm(url.Values{
		"network": {"custom"}, "validator": {"", "", ""}, "moniker": {"alice", "bob", "carol"}, "power": {"40", "40", "20"},
	}))
	path := "/admin/polls/" + p.ID
	app.answer(t, p, "Kai", "bob")
	form := formAt(t, c.get(path), path+"/valset")
	if got := form["moniker"]; !slices.Equal(got, []string{"alice", "bob", "carol"}) {
		t.Fatalf("monikers in the form = %v", got)
	}
	id := func(i int) string { return form["validator"][i] }

	refused := c.post(path+"/valset", url.Values{"seen": form["seen"], "validator": {id(0)}, "moniker": {"alice"}, "power": {"lots"}})
	wantStatus(t, refused, http.StatusUnprocessableEntity)
	wantText(t, refused, "whole number", `value="lots"`)

	page := c.post(path+"/valset", url.Values{"seen": form["seen"], "validator": {id(0), id(2), ""}, "moniker": {"alice", "carol", "dan"}, "power": {"50", "20", "10"}})
	wantText(t, page, "bob", "Kai")
	if got := monikers(app.poll(t, p.ID)); len(got) != 3 || got[0] != "alice 40" {
		t.Errorf("valset = %v before confirming, want it unchanged", got)
	}
	c.follow(c.post(path+"/valset", formAt(t, page, path+"/valset")))
	if got := fmt.Sprint(monikers(app.poll(t, p.ID))); got != "[alice 50 carol 20 dan 10]" {
		t.Errorf("valset = %s", got)
	}
}

func TestEditPoll(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	past := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Hour)
	later := time.Now().UTC().Add(240 * time.Hour).Truncate(time.Hour)
	p := app.createPoll(t, func(n *store.NewPoll) { n.Slots = []time.Time{past, later} })
	app.answer(t, p, "Kai", "alpha", p.Slots[0].ID, p.Slots[1].ID)
	path := "/admin/polls/" + p.ID + "/edit"

	form := formAt(t, c.get(path), path)
	form.Set("title", "Renamed")
	form.Set("zone", "UTC")
	form.Set("day", dayIn(5))
	form.Set("time", "09:00")
	c.follow(c.post(path, form))
	got := app.poll(t, p.ID)
	if got.Title != "Renamed" || len(got.Slots) != 3 || len(got.Answers[0].Yes) != 2 {
		t.Errorf("poll = %+v, want a new title, three slots and Kai's two Yes", got)
	}

	form.Set("seen", got.Version())
	form.Set("drop", later.Format(time.RFC3339))
	page := c.post(path, form)
	wantText(t, page, "1 operator said Yes")
	if n := len(app.poll(t, p.ID).Slots); n != 3 {
		t.Errorf("%d slots before confirming, want 3", n)
	}
	c.follow(c.post(path, formAt(t, page, path)))
	if got := app.poll(t, p.ID); len(got.Slots) != 2 || len(got.Answers[0].Yes) != 1 {
		t.Errorf("poll = %+v, want the later slot removed", got)
	}

	form.Set("seen", app.poll(t, p.ID).Version())
	// A past instant counts as kept only if the poll has it.
	form.Set("keep", past.Add(-time.Hour).Format(time.RFC3339))
	wantStatus(t, c.post(path, form), http.StatusUnprocessableEntity)
	form.Set("title", "")
	wantText(t, c.post(path, form), "Give the poll a title")
}

// Two admins edit the same poll: the second one to save must not undo the first.
func TestStaleAdminPages(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.created(t, newPollForm(url.Values{"network": {"custom"}, "validator": {""}, "moniker": {"alice"}, "power": {"20"}}))
	path := "/admin/polls/" + p.ID
	details, vals := formAt(t, c.get(path+"/edit"), path+"/edit"), formAt(t, c.get(path), path+"/valset")

	other := formAt(t, c.get(path), path+"/valset")
	other.Add("validator", "")
	other.Add("moniker", "bob")
	other.Add("power", "100")
	c.follow(c.post(path+"/valset", other))
	before := app.poll(t, p.ID)

	details.Set("title", "Typo fixed")
	for action, stale := range map[string]url.Values{"/edit": details, "/valset": vals} {
		r := c.post(path+action, stale)
		wantStatus(t, r, http.StatusConflict)
		wantText(t, r, "Someone changed this poll while you were editing it.")
		if got := app.poll(t, p.ID); fmt.Sprint(got) != fmt.Sprint(before) {
			t.Errorf("%s: a stale form changed the poll", action)
		}
		fresh := formAt(t, r, path+action)
		if fresh.Get("seen") != before.Version() {
			t.Errorf("%s: the page shown again is not the current one", action)
		}
	}
}

func TestCustomValidatorRetyped(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.created(t, newPollForm(url.Values{"network": {"custom"}, "validator": {""}, "moniker": {"alice"}, "power": {"20"}}))
	app.answer(t, p, "Kai", "alice", p.Slots[0].ID)
	form := formAt(t, c.get("/admin/polls/"+p.ID), "/admin/polls/"+p.ID+"/valset")
	form["validator"] = []string{""}
	c.follow(c.post("/admin/polls/"+p.ID+"/valset", form))
	got := app.poll(t, p.ID)
	if count := got.CountSlot(got.Slots[0].ID); count.Yes != 20 {
		t.Errorf("Kai's answer counts %d, want 20", count.Yes)
	}
}

func TestPasswordChange(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.createPoll(t, nil)
	path := "/admin/polls/" + p.ID + "/password"
	for _, password := range []string{"first", "second"} {
		c.follow(c.post(path, url.Values{"password": {password}}))
		if !auth.CheckPassword(app.poll(t, p.ID).PasswordHash, password) {
			t.Errorf("%q does not open the poll", password)
		}
	}
	for _, refused := range []string{"", strings.Repeat("x", 73)} {
		wantStatus(t, c.post(path, url.Values{"password": {refused}}), http.StatusUnprocessableEntity)
		if !auth.CheckPassword(app.poll(t, p.ID).PasswordHash, "second") {
			t.Error("a refused password replaced the old one")
		}
	}
	c.follow(c.post(path, url.Values{"remove": {"yes"}}))
	if hash := app.poll(t, p.ID).PasswordHash; hash != "" {
		t.Errorf("password hash = %q after removing it", hash)
	}
}

func TestClose(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.createPoll(t, nil)
	path := "/admin/polls/" + p.ID
	for _, closed := range []bool{true, false} {
		c.follow(c.post(path+"/closed", formAt(t, c.get(path), path+"/closed")))
		if got := app.poll(t, p.ID).Closed; got != closed {
			t.Errorf("closed = %v, want %v", got, closed)
		}
	}
}

func TestNewPrivateLink(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	operator, admin := app.browser(t), app.browser(t)
	operator.post("/p/"+p.ID+"/answer", fill(t, operator.get("/p/"+p.ID), "Bo", idOf(t, p, "Beta")))
	old := operator.cookie(p, "edit")
	path := "/admin/polls/" + p.ID

	page := admin.post(fmt.Sprintf("%s/answers/%d/link", path, app.poll(t, p.ID).Answers[0].ID), nil)
	m := regexp.MustCompile(regexp.QuoteMeta(app.url+"/p/"+p.ID) + `#edit=([A-Z2-7]{26})`).FindStringSubmatch(page.body)
	if m == nil {
		t.Fatalf("no private link in:\n%s", page.body)
	}
	wantNoText(t, admin.get(path), "#edit=")
	if got := form(t, operator.get("/p/"+p.ID)).Get("name"); got != "" {
		t.Errorf("the old cookie still opens the answer of %q", got)
	}
	wantText(t, operator.follow(operator.post("/p/"+p.ID+"/edit-link", url.Values{"token": {old}})), "no longer works")
	if got := form(t, operator.follow(operator.post("/p/"+p.ID+"/edit-link", url.Values{"token": {m[1]}}))).Get("name"); got != "Bo" {
		t.Errorf("the new link opens the answer of %q, want Bo", got)
	}
}

func TestAdminDeletes(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	c := app.browser(t)
	p := app.createPoll(t, nil)
	app.answer(t, p, "Kai", "alpha")
	if err := app.store.SetClosed(t.Context(), p.ID, true); err != nil {
		t.Fatal(err)
	}
	path := "/admin/polls/" + p.ID
	answer := fmt.Sprintf("%s/answers/%d/delete", path, app.poll(t, p.ID).Answers[0].ID)
	page := c.post(answer, nil)
	wantText(t, page, "Kai", "alpha")
	if n := len(app.poll(t, p.ID).Answers); n != 1 {
		t.Fatal("deleted without confirmation")
	}
	c.follow(c.post(answer, formAt(t, page, answer)))
	if n := len(app.poll(t, p.ID).Answers); n != 0 {
		t.Errorf("%d answers left, want none", n)
	}
	wantStatus(t, c.post(answer, url.Values{"confirm": {"yes"}}), http.StatusNotFound)

	page = c.post(path+"/delete", nil)
	wantText(t, page, "Test upgrade")
	wantStatus(t, c.get(path), http.StatusOK)
	c.follow(c.post(path+"/delete", formAt(t, page, path+"/delete")))
	wantStatus(t, c.get(path), http.StatusNotFound)
	wantStatus(t, c.get("/p/"+p.ID), http.StatusNotFound)
}

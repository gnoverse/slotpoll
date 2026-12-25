package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

func TestPollPageCounts(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) {
		n.Validators = nil
		for i := range 7 {
			n.Validators = append(n.Validators, poll.Validator{Address: fmt.Sprint("g1big", i), Moniker: fmt.Sprint("big", i), Power: 60})
		}
		for i := range 10 {
			n.Validators = append(n.Validators, poll.Validator{Address: fmt.Sprint("g1small", i), Moniker: fmt.Sprint("small", i), Power: 20})
		}
	})
	wantText(t, app.browser(t).get("/p/"+p.ID), "No slot has enough voting power yet", "at least 414 of 620")

	for i := range 7 { // 420 in the first slot, 360 in the second
		slots := []int64{p.Slots[0].ID, p.Slots[1].ID}
		if i == 6 {
			slots = slots[:1]
		}
		app.answer(t, p, "Alex", fmt.Sprint("big", i), slots...)
	}
	app.answer(t, p, "Alex", "small0", p.Slots[1].ID)
	app.answer(t, p, "Alex", "small1", p.Slots[1].ID)
	page := app.browser(t).get("/p/" + p.ID)
	wantText(t, page, "420/620 (67.7%)", "400/620 (64.5%)", "1 of 2 slots has enough voting power", fmt.Sprintf(`href="#slot-%d"`, p.Slots[0].ID))
	wantNoText(t, page, fmt.Sprintf(`href="#slot-%d"`, p.Slots[1].ID))
	for i, enough := range []bool{true, false} {
		header := regexp.MustCompile(fmt.Sprintf(`<th id="slot-%d"[^>]*>`, p.Slots[i].ID)).FindString(page.body)
		if header == "" || strings.Contains(header, "enough") != enough {
			t.Errorf("header of slot %d is %q, want class enough: %v", i+1, header, enough)
		}
	}
}

func TestPollPageBestSlots(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) {
		n.Slots = nil
		for i := range 6 {
			n.Slots = append(n.Slots, slot1.Add(time.Duration(i)*time.Hour))
		}
	})
	var all []int64
	for _, s := range p.Slots {
		all = append(all, s.ID)
	}
	app.answer(t, p, "Alex", "alpha", all...)
	app.answer(t, p, "Alex", "Beta", all...)
	app.answer(t, p, "Alex", "gamma", append(all[:4:4], all[5])...) // 120, and 150 with delta
	app.answer(t, p, "Alex", "delta", all[4], all[5])               // 130 without gamma
	page := app.browser(t).get("/p/" + p.ID)
	wantText(t, page, "6 of 6 slots have enough voting power")
	var got []string
	for _, m := range regexp.MustCompile(`href="#slot-(\d+)"`).FindAllStringSubmatch(page.body, -1) {
		got = append(got, m[1])
	}
	want := fmt.Sprint([]int64{p.Slots[5].ID, p.Slots[4].ID, p.Slots[0].ID, p.Slots[1].ID})
	if fmt.Sprint(got) != want {
		t.Errorf("linked slots = %v, want %v", got, want)
	}
}

func TestPollPageRows(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	app.answer(t, p, "Kai", "gamma", p.Slots[0].ID)
	app.answer(t, p, "Noor", "gamma")
	app.answer(t, p, "Yuki", "gamma")
	app.answer(t, p, "Sam", "Beta")
	page := app.browser(t).get("/p/" + p.ID)
	wantText(t, page, "60 (40.0%)", "1 of 3", "3 operators", "Kai", "Noor", "Yuki", `aria-expanded="false"`)
	var rows []string
	for _, m := range regexp.MustCompile(`<tr class="(validator[^"]*)"[^>]*data-moniker="([^"]+)"`).FindAllStringSubmatch(page.body, -1) {
		rows = append(rows, m[2]+"/"+m[1])
	}
	want := "[Beta/validator gamma/validator alpha/validator silent delta/validator silent]"
	if fmt.Sprint(rows) != want {
		t.Errorf("rows = %v, want %s", rows, want)
	}
	if n := strings.Count(page.body, `<tr class="operator"`); n != 3 {
		t.Errorf("%d operator rows, want 3: gamma's only", n)
	}
}

func TestPollPageSharedMoniker(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) {
		n.Validators = []poll.Validator{
			{Address: "g1rcl38epnygyxvq2ey068uxdcnptqmzk2wnmvx8", Moniker: "twin", Power: 20},
			{Address: "g1re5g2h0mzwg8keladjvqu75l7ee8c0a6qc985v", Moniker: "twin", Power: 20},
			{Address: "g180gwv8tjclsqqj6hlgm7gmmrzl6l69xfg3r88p", Moniker: "single", Power: 20},
		}
	})
	page := app.browser(t).get("/p/" + p.ID)
	wantText(t, page, "g1rcl3…mvx8", "g1re5g…985v")
	wantNoText(t, page, "g180gw")
}

func TestPollPageEscapes(t *testing.T) {
	t.Parallel()
	const attack = "<script>alert(1)</script>"
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) { n.Validators[0].Moniker, n.Title = attack, attack })
	app.answer(t, p, attack, attack)
	page := app.browser(t).get("/p/" + p.ID)
	wantNoText(t, page, attack)
	wantText(t, page, "&lt;script&gt;alert(1)&lt;/script&gt;")
}

func TestPollPageTimes(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	r, err := http.NewRequest(http.MethodGet, app.url+"/p/"+p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.AddCookie(&http.Cookie{Name: "tz", Value: "Asia/Tokyo"})
	wantText(t, app.browser(t).do(r), "Tue 12 Jan", "16:00 UTC", "Wed 01:00 Tokyo")
	wantNoText(t, app.browser(t).get("/p/"+p.ID), "Tokyo")
}

func TestPassword(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	hash := hashed(t, "right")
	p := app.createPoll(t, func(n *store.NewPoll) { n.PasswordHash = hash })
	app.answer(t, p, "Kai", "alpha")
	path := "/p/" + p.ID
	c := app.browser(t)

	page := c.get(path)
	wantText(t, page, `type="password"`)
	wantNoText(t, page, "Test upgrade", "alpha", "Kai")
	wrong := c.post(path+"/password", url.Values{"password": {"wrong"}})
	wantStatus(t, wrong, http.StatusUnauthorized)
	wantText(t, wrong, "Wrong password")

	right := c.post(path+"/password", url.Values{"password": {"right"}})
	for _, k := range right.Cookies() {
		if k.Path != path || !k.HttpOnly || k.SameSite != http.SameSiteLaxMode {
			t.Errorf("cookie %+v: want path %s, HttpOnly and SameSite=Lax", k, path)
		}
	}
	wantText(t, c.follow(right), "Test upgrade", "Kai")

	if err := app.store.SetPassword(t.Context(), p.ID, hash); err != nil {
		t.Fatal(err)
	}
	wantNoText(t, c.get(path), "Test upgrade")
}

func TestPasswordTriesAreLimitedPerAddress(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	hash := hashed(t, "right")
	p := app.createPoll(t, func(n *store.NewPoll) { n.PasswordHash = hash })
	handler := New(Config{Store: app.store, Admins: noAdmin{}, Log: slog.New(slog.DiscardHandler)})
	try := func(password, address string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/p/"+p.ID+"/password", strings.NewReader("password="+password))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		// The client can send any value; the load balancer appends the real one.
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("%d.0.0.1, %s", time.Now().Nanosecond()%200, address))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for range 10 {
		if got := try("wrong", "192.0.2.1").Code; got != http.StatusUnauthorized {
			t.Fatalf("wrong password: status = %d, want 401", got)
		}
	}
	if got := try("right", "192.0.2.1").Code; got != http.StatusTooManyRequests {
		t.Errorf("11th try: status = %d, want 429", got)
	}
	other := try("right", "192.0.2.2")
	if other.Code != http.StatusSeeOther {
		t.Errorf("another address: status = %d, want 303", other.Code)
	}
	if cookie := other.Header().Get("Set-Cookie"); !strings.Contains(cookie, "Secure") {
		t.Errorf("cookie %q is not Secure outside local mode", cookie)
	}
}

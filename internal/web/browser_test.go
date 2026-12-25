//go:build browser

package web

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/mxschmitt/playwright-go"

	"slotpoll/internal/poll"
	"slotpoll/internal/store"
	"slotpoll/internal/valset"
)

// chromium is shared by the tests; each test opens its own contexts in it.
var chromium playwright.Browser

func TestMain(m *testing.M) {
	os.Exit(func() int {
		pw, err := playwright.Run()
		if err != nil {
			fmt.Fprintln(os.Stderr, "start playwright (make install-browsers):", err)
			return 1
		}
		defer func() { _ = pw.Stop() }()
		chromium, err = pw.Chromium.Launch()
		if err != nil {
			fmt.Fprintln(os.Stderr, "start chromium (make install-browsers):", err)
			return 1
		}
		return m.Run()
	}())
}

// ---- Helpers

var expect = playwright.NewPlaywrightAssertions(5000)

// tab is a page of its own browser context. Its methods fail the test.
type tab struct {
	playwright.Page
	t    *testing.T
	base string
}

// openBrowser returns a page in a new context, like another person's browser.
// The test fails if the page logs an error, which includes anything the
// content security policy blocks.
func (a *testApp) openBrowser(t *testing.T, options playwright.BrowserNewContextOptions) *tab {
	t.Helper()
	if options.TimezoneId == nil {
		options.TimezoneId = playwright.String("UTC")
	}
	context, err := chromium.NewContext(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = context.Close() })
	context.SetDefaultTimeout(5000)
	page, err := context.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	page.OnConsole(func(m playwright.ConsoleMessage) {
		if m.Type() == "error" {
			t.Errorf("console: %s", m.Text())
		}
	})
	page.OnPageError(func(err error) { t.Errorf("script: %v", err) })
	return &tab{Page: page, t: t, base: a.url}
}

func (b *tab) must(err error) {
	b.t.Helper()
	if err != nil {
		if dir := os.Getenv("SCREENSHOTS"); dir != "" {
			b.shoot(dir, "failed-"+b.t.Name())
		}
		b.t.Fatal(err)
	}
}

func (b *tab) visit(path string) {
	b.t.Helper()
	_, err := b.Goto(b.base + path)
	b.must(err)
}

func (b *tab) click(selector string) { b.t.Helper(); b.must(b.Locator(selector).Click()) }

func (b *tab) fill(selector, value string) {
	b.t.Helper()
	b.must(b.Locator(selector).Fill(value))
}

func (b *tab) choose(selector, label string) {
	b.t.Helper()
	_, err := b.Locator(selector).SelectOption(playwright.SelectOptionValues{Labels: &[]string{label}})
	b.must(err)
}

func (b *tab) wantText(selector, text string) {
	b.t.Helper()
	b.must(expect.Locator(b.Locator(selector)).ToContainText(text))
}

func (b *tab) wantValue(selector, value string) {
	b.t.Helper()
	b.must(expect.Locator(b.Locator(selector)).ToHaveValue(value))
}

func (b *tab) wantCount(selector string, n int) {
	b.t.Helper()
	b.must(expect.Locator(b.Locator(selector)).ToHaveCount(n))
}

// number evaluates a script that returns a number.
func (b *tab) number(script string) float64 {
	b.t.Helper()
	v, err := b.Evaluate(script)
	b.must(err)
	switch n := v.(type) {
	case int:
		return float64(n)
	case float64:
		return n
	}
	b.t.Fatalf("%s = %v (%T), want a number", script, v, v)
	return 0
}

// isTrue checks a script's result.
func (b *tab) isTrue(what, script string) {
	b.t.Helper()
	v, err := b.Evaluate(script)
	b.must(err)
	if v != true {
		b.t.Errorf("%s: got %v", what, v)
	}
}

// eventually waits for a script to return true.
func (b *tab) eventually(what, script string) {
	b.t.Helper()
	for range 100 {
		v, err := b.Evaluate(script)
		b.must(err)
		if v == true {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	b.t.Errorf("%s: still not after 5 seconds", what)
}

func (b *tab) shoot(dir, name string) {
	b.t.Helper()
	path := filepath.Join(dir, strings.ReplaceAll(name, "/", "-")+".png")
	if _, err := b.Screenshot(playwright.PageScreenshotOptions{Path: &path, FullPage: playwright.Bool(true)}); err != nil {
		b.t.Error(err)
	}
}

// screenshot keeps a picture of the page when SCREENSHOTS names a folder.
func (b *tab) screenshot(name string) {
	b.t.Helper()
	if dir := os.Getenv("SCREENSHOTS"); dir != "" {
		b.shoot(dir, name)
	}
}

// ---- Poll page

func TestBrowserTimezone(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	b := app.openBrowser(t, playwright.BrowserNewContextOptions{TimezoneId: playwright.String("Asia/Tokyo")})
	b.visit("/p/" + p.ID)
	b.wantText("#grid", "Wed 01:00 Tokyo")
	b.choose("#tz", "Europe/Paris")
	b.wantText("#grid", "17:00 Paris")
	_, err := b.Reload()
	b.must(err)
	b.wantText("#grid", "17:00 Paris")
	b.wantValue("#tz", "Europe/Paris")
}

func TestBrowserGrid(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	snapshot, err := valset.Fetch(t.Context(), http.DefaultClient, app.source+"/onyx")
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("W", poll.MaxName)
	p := app.createPoll(t, func(n *store.NewPoll) {
		n.Title, n.Network, n.Validators, n.Slots = "Onyx upgrade", poll.Onyx, snapshot.Validators, nil
		n.Validators[0].Moniker = long
		for day := range 10 {
			for hour := range 4 {
				n.Slots = append(n.Slots, slot1.AddDate(0, 0, day).Add(time.Duration(hour)*2*time.Hour))
			}
		}
	})
	for i, v := range p.Validators {
		if i%3 == 1 {
			continue
		}
		var yes []int64
		for j, s := range p.Slots {
			if (i*7+j*5)%11 < 6 {
				yes = append(yes, s.ID)
			}
		}
		app.answer(t, p, "Sam", v.Moniker, yes...)
		if i%5 == 0 {
			app.answer(t, p, "Zoë 🚀", v.Moniker, p.Slots[0].ID)
		}
	}
	p = app.poll(t, p.ID)

	for name, size := range map[string]playwright.Size{"wide": {Width: 1280, Height: 900}, "narrow": {Width: 390, Height: 844}} {
		t.Run(name, func(t *testing.T) {
			b := app.openBrowser(t, playwright.BrowserNewContextOptions{Viewport: &size})
			b.visit("/p/" + p.ID)
			b.screenshot("grid-" + name)
			b.isTrue("page does not scroll sideways", `document.documentElement.scrollWidth <= innerWidth`)
			b.isTrue("a long moniker leaves the names column as wide as set", `
				document.querySelector('.heads .pin1').offsetWidth === parseInt(getComputedStyle(document.documentElement).getPropertyValue('--name'))`)

			for i, slot := range p.Slots {
				count := p.CountSlot(slot.ID)
				bar := fmt.Sprintf("document.querySelector('#slot-%d .bar').getBoundingClientRect()", slot.ID)
				width := b.number(bar + ".width")
				filled := b.number(fmt.Sprintf(`(() => { const r = [...document.querySelectorAll('#slot-%d .part')].map(e => e.getBoundingClientRect());
					return r.length ? r.at(-1).right - %s.left : 0 })()`, slot.ID, bar))
				if want := width * float64(count.Yes) / float64(count.Total); width < 90 || math.Abs(filled-want) > 1 {
					t.Errorf("slot %d: %.1f of %.1f px filled, want %.1f", i, filled, width, want)
				}
				mark := b.number(fmt.Sprintf("document.querySelector('#slot-%d .mark').getBoundingClientRect().left - %s.left", slot.ID, bar))
				if math.Abs(mark-width*2/3) > 1 {
					t.Errorf("slot %d: 2/3 mark at %.1f of %.1f px", i, mark, width)
				}
			}

			more := b.Locator(".more").First()
			b.must(more.Focus())
			b.must(b.Keyboard().Press("Enter"))
			b.must(expect.Locator(more).ToHaveAttribute("aria-expanded", "true"))
			b.wantCount(".operator:visible", 2)

			b.isTrue("the window scrolls to the whole grid", `(document.getElementById('grid').scrollIntoView(), true)`)
			b.isTrue("the grid scrolls both ways", `(() => { const g = document.getElementById('grid'); g.scrollTo({left: 1500, top: 700, behavior: 'instant'}); return g.scrollLeft > 1000 && g.scrollTop > 300 })()`)
			b.screenshot("scrolled-" + name)
			// Each element must be the one painted at its place, not just be there.
			b.isTrue("headers, the viewer's row and names stay in view", `(() => {
				const g = document.getElementById('grid').getBoundingClientRect()
				const painted = (x, y, selector) => !!document.elementFromPoint(x, y)?.closest(selector)
				const right = g.right - 60, row = s => { const r = document.querySelector(s).getBoundingClientRect(); return r.top + r.height / 2 }
				return painted(right, row('.heads'), '.heads') && painted(right, row('.mine'), '.mine') && painted(g.left + 40, row('.mine'), '.mine .pin1')
					&& painted(g.left + 40, g.bottom - 60, 'tbody .pin1')
			})()`)

			link := b.Locator(".passing a").Last()
			id, err := link.GetAttribute("href")
			b.must(err)
			b.must(link.Click())
			b.eventually("the linked slot is in view", fmt.Sprintf(`(() => { const c = document.querySelector('%s').getBoundingClientRect(), g = document.getElementById('grid').getBoundingClientRect()
				const pinned = Math.max(...[...document.querySelectorAll('.heads .pin1, .heads .pin2')].filter(e => getComputedStyle(e).position === 'sticky').map(e => e.getBoundingClientRect().right))
				return c.left >= pinned - 1 && c.right <= g.right + 1 })()`, id))
		})
	}
}

// ---- Answering

// answerAs fills and saves the form of an open poll page.
func (b *tab) answerAs(name, moniker string, slots ...int64) {
	b.t.Helper()
	b.fill("[name=name]", name)
	b.choose("[name=validator]", moniker)
	for _, id := range slots {
		b.click(fmt.Sprintf(".switch:has([value='%d'])", id))
	}
	b.click("text=Save my answer")
	b.wantText(".notice", "Your answer is saved")
}

func TestBrowserAnswer(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	b := app.openBrowser(t, playwright.BrowserNewContextOptions{Permissions: []string{"clipboard-read", "clipboard-write"}})
	b.visit("/p/" + p.ID)
	b.wantText("#unsaved", "")
	b.click(fmt.Sprintf(".switch:has([value='%d'])", p.Slots[0].ID))
	b.wantText("#unsaved", "You have unsaved changes")
	b.wantText(fmt.Sprintf("#slot-%d .count", p.Slots[0].ID), "0/150 (0.0%)")
	b.answerAs("Alex", "alpha")
	b.wantText(fmt.Sprintf("#slot-%d .count", p.Slots[0].ID), "60/150 (40.0%)")
	b.must(expect.Locator(b.Locator("#unsaved")).ToHaveText(""))
	b.screenshot("answered")

	b.click("text=Copy link")
	b.wantText("[data-copy]", "Copied")
	copied, err := b.Evaluate("navigator.clipboard.readText()")
	b.must(err)
	link, err := b.Locator("#private-link").InputValue()
	b.must(err)
	if copied != link || !strings.Contains(link, "#edit=") {
		t.Errorf("copied %q, want the private link %q", copied, link)
	}

	accept := false
	b.OnDialog(func(d playwright.Dialog) {
		if accept {
			_ = d.Accept()
		} else {
			_ = d.Dismiss()
		}
	})
	b.click("text=Delete my answer")
	_, err = b.Reload()
	b.must(err)
	b.wantValue("[name=name]", "Alex")
	accept = true
	b.click("text=Delete my answer")
	b.wantText(".notice", "Your answer is deleted")
	b.wantValue("[name=name]", "")
}

func TestBrowserEditLink(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	hash := hashed(t, "right")
	for name, password := range map[string]string{"open": "", "with password": hash} {
		t.Run(name, func(t *testing.T) {
			p := app.createPoll(t, func(n *store.NewPoll) { n.PasswordHash = password })
			token := app.answer(t, p, "Ada", "alpha", p.Slots[0].ID)
			b := app.openBrowser(t, playwright.BrowserNewContextOptions{TimezoneId: playwright.String("Asia/Tokyo")})
			b.visit("/p/" + p.ID + "#edit=" + token)
			if password != "" {
				b.fill("[name=password]", "right")
				b.click("text=Open the poll")
			}
			b.wantValue("[name=name]", "Ada")
			b.wantText("#grid", "Tokyo")
			if strings.Contains(b.URL(), "edit=") {
				t.Errorf("address still holds the token: %s", b.URL())
			}
			// Pasting a link into a tab that shows the poll does not load a page.
			other := app.answer(t, p, "Bo", "Beta")
			_, err := b.Evaluate("location.hash = 'edit=" + other + "'")
			b.must(err)
			b.wantValue("[name=name]", "Bo")
		})
	}
}

// ---- Admin

// pickDay turns on a day of next month in the calendar, which must show it.
func (b *tab) pickDay(day int) time.Time {
	b.t.Helper()
	now := time.Now()
	at := time.Date(now.Year(), now.Month()+1, day, 0, 0, 0, 0, time.UTC)
	b.click(fmt.Sprintf("#calendar [data-day='%s']", at.Format(time.DateOnly)))
	return at
}

func (b *tab) addTime(clock string) {
	b.t.Helper()
	b.fill("#time", clock)
	b.click("#add-time")
}

// savedPoll returns the poll whose manage page is shown.
func (b *tab) savedPoll(app *testApp) poll.Poll {
	b.t.Helper()
	b.must(expect.Page(b.Page).ToHaveURL(regexp.MustCompile(`/admin/polls/[a-z0-9]{26}$`)))
	return app.poll(b.t, b.URL()[strings.LastIndex(b.URL(), "/")+1:])
}

func TestBrowserSlotPicker(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	b := app.openBrowser(t, playwright.BrowserNewContextOptions{TimezoneId: playwright.String("Europe/Paris")})
	b.visit("/admin/new")
	b.fill("[name=title]", "Picked")
	b.choose("[name=zone]", "Europe/Paris")
	b.click("#next")
	first, second := b.pickDay(10), b.pickDay(11)
	b.addTime("14:00")
	b.addTime("16:00")
	b.wantText("#slots h3", "4 slots in this poll")
	b.wantText("#slots", "14:00 Paris")
	b.screenshot("new-poll")

	b.click("#slots [data-drop] >> nth=0")
	b.wantText("#slots h3", "3 slots in this poll")
	b.pickDay(10)
	b.wantText("#slots h3", "2 slots in this poll")
	b.pickDay(10)
	b.wantText("#slots h3", "4 slots in this poll")
	b.click("#slots [data-drop] >> nth=3")
	b.wantText("#slots h3", "3 slots in this poll")
	b.addTime("18:00")
	b.wantText("#slots h3", "5 slots in this poll")
	b.click("#times [data-time='18:00']")
	b.wantText("#slots h3", "3 slots in this poll")
	b.click("text=Create poll")

	var want []time.Time
	for _, s := range []struct {
		day   time.Time
		clock string
	}{{first, "14:00"}, {first, "16:00"}, {second, "14:00"}} {
		at, err := wallClock(s.day.Format(time.DateOnly), s.clock, zone(t, "Europe/Paris"))
		b.must(err)
		want = append(want, at)
	}
	var got []time.Time
	for _, s := range b.savedPoll(app).Slots {
		got = append(got, s.At)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("stored slots (-want +got):\n%s", diff)
	}

	b.click("text=Edit poll")
	b.click("#slots [data-drop] >> nth=0")
	b.wantText("#slots h3", "2 slots in this poll")
	b.click("text=Save changes")
	b.wantText(".notice", "The poll is updated")
	if n := len(b.savedPoll(app).Slots); n != 2 {
		t.Errorf("%d slots after editing, want 2", n)
	}
}

func TestBrowserCustomValset(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	b := app.openBrowser(t, playwright.BrowserNewContextOptions{Viewport: &playwright.Size{Width: 390, Height: 844}})
	b.visit("/admin/new")
	b.fill("[name=title]", "Rehearsal")
	b.click(".seg label:has([value=custom])")
	b.fill("[name=moniker]", "alice")
	b.fill("[name=power]", "40")
	for i, name := range []string{"bob", "carol"} {
		b.click("#add-row")
		b.fill(fmt.Sprintf("[name=moniker] >> nth=%d", i+1), name)
		b.fill(fmt.Sprintf("[name=power] >> nth=%d", i+1), "20")
	}
	b.click("[data-remove-row] >> nth=1")
	b.wantCount("#rows .line", 2)
	b.click("#next")
	b.pickDay(10)
	b.addTime("14:00")
	b.wantText("#slots h3", "1 slot in this poll")
	b.isTrue("page does not scroll sideways", `document.documentElement.scrollWidth <= innerWidth`)
	b.screenshot("custom-narrow")
	b.click("text=Create poll")
	if got := fmt.Sprint(monikers(b.savedPoll(app))); got != "[alice 40 carol 20]" {
		t.Errorf("valset = %s", got)
	}
}

func TestBrowserAdminTimezone(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	b := app.openBrowser(t, playwright.BrowserNewContextOptions{})
	accept := false
	b.OnDialog(func(d playwright.Dialog) {
		if accept {
			_ = d.Accept()
		} else {
			_ = d.Dismiss()
		}
	})
	b.visit("/admin/new")
	b.fill("[name=title]", "Typed")
	b.choose("#tz", "Asia/Tokyo")
	b.wantValue("#tz", "UTC")
	b.wantValue("[name=title]", "Typed")
	accept = true
	b.choose("#tz", "Asia/Tokyo")
	b.wantValue("[name=title]", "")
	b.wantValue("#tz", "Asia/Tokyo")

	// A page that came from sending a form is not sent again.
	p := app.createPoll(t, nil)
	app.answer(t, p, "Ada", "alpha")
	b.visit("/admin/polls/" + p.ID)
	b.click("text=New private link")
	link, err := b.Locator("#new-link").InputValue()
	b.must(err)
	b.choose("#tz", "Europe/Paris")
	b.wantCount("#new-link", 0)
	operator := app.openBrowser(t, playwright.BrowserNewContextOptions{})
	operator.visit(strings.TrimPrefix(link, app.url))
	operator.wantValue("[name=name]", "Ada")
}

func TestBrowserMainPath(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	admin := app.openBrowser(t, playwright.BrowserNewContextOptions{})
	admin.visit("/admin")
	admin.click("text=New poll")
	admin.fill("[name=title]", "Mainnet upgrade")
	admin.fill("[name=password]", "right")
	admin.click("#next")
	admin.pickDay(12)
	admin.addTime("14:00")
	admin.addTime("16:00")
	admin.wantText("#slots h3", "2 slots in this poll")
	admin.click("text=Create poll")
	p := admin.savedPoll(app)
	link, err := admin.Locator("#poll-link").InputValue()
	admin.must(err)

	operator := app.openBrowser(t, playwright.BrowserNewContextOptions{})
	operator.visit(strings.TrimPrefix(link, app.url))
	operator.fill("[name=password]", "right")
	operator.click("text=Open the poll")
	operator.answerAs("Kai", "UTSA", p.Slots[0].ID)
	_, err = operator.Reload()
	operator.must(err)
	operator.wantValue("[name=name]", "Kai")
	operator.answerAs("Kai", "UTSA", p.Slots[1].ID)
	private, err := operator.Locator("#private-link").InputValue()
	operator.must(err)

	phone := app.openBrowser(t, playwright.BrowserNewContextOptions{Viewport: &playwright.Size{Width: 390, Height: 844}})
	phone.visit(strings.TrimPrefix(private, app.url))
	phone.fill("[name=password]", "right")
	phone.click("text=Open the poll")
	phone.wantValue("[name=name]", "Kai")
	phone.answerAs("Kai", "UTSA", p.Slots[0].ID) // switches it back to No
	if a := app.poll(t, p.ID).Answers; len(a) != 1 || len(a[0].Yes) != 1 || !a[0].Yes[p.Slots[1].ID] {
		t.Errorf("answers = %+v, want one with a Yes for the second slot", a)
	}

	app.changeMainnet(t, func(vals []map[string]any) []map[string]any {
		for _, v := range vals {
			if v["name"] == "UTSA" {
				v["voting_power"] = "60"
			}
		}
		return vals
	})
	admin.click("text=Check for changes")
	admin.wantText(".diff", "UTSA, from 20 to 60")
	admin.screenshot("manage")
	admin.click("text=Update valset")
	admin.wantText(".notice", "The valset is updated")
	admin.click("text=Close poll")
	admin.wantText(".notice", "The poll is closed")

	_, err = operator.Reload()
	operator.must(err)
	operator.wantText("main", "This poll is closed")
	operator.wantText(fmt.Sprintf("#slot-%d .count", p.Slots[1].ID), "60/660 (9.1%)")
	operator.wantCount("#answer", 0)
	admin.visit("/admin")
	admin.wantText("table", "1 of 17")
	admin.screenshot("polls")
}

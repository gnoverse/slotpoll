package web

import (
	"bytes"
	"errors"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

// ---- Helpers

// logBuffer is a log destination that handlers write to concurrently.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// testApp is the real application on a real database, reading valsets from a
// server that answers what gnockpit did on 2026-12-25.
type testApp struct {
	store    *store.Store
	url      string
	source   string // address of the server playing gnockpit
	log      *logBuffer
	gnockpit map[poll.Network]string // the body served for each network; empty for an error
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() }) // TestHealthz closes it first
	app := &testApp{store: s, log: &logBuffer{}, gnockpit: map[poll.Network]string{}}
	for _, n := range []poll.Network{poll.Mainnet, poll.Onyx} {
		body, err := os.ReadFile("../valset/testdata/" + string(n) + ".json")
		if err != nil {
			t.Fatal(err)
		}
		app.gnockpit[n] = string(body)
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := app.gnockpit[poll.Network(r.URL.Path[1:])]
		if body == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(source.Close)
	app.source = source.URL
	server := httptest.NewUnstartedServer(nil)
	app.url = "http://" + server.Listener.Addr().String()
	server.Config.Handler = New(Config{
		Store: s, Admins: auth.LocalAdmin("admin@example.com"), HTTPClient: source.Client(),
		Networks: map[poll.Network]string{poll.Mainnet: source.URL + "/mainnet", poll.Onyx: source.URL + "/onyx"},
		BaseURL:  app.url, Local: true, Log: slog.New(slog.NewTextHandler(app.log, nil)),
	})
	server.Start()
	t.Cleanup(server.Close)
	return app
}

var (
	slot1 = time.Date(2027, 1, 12, 14, 0, 0, 0, time.UTC)
	slot2 = time.Date(2027, 1, 12, 16, 0, 0, 0, time.UTC)
	slot3 = time.Date(2027, 1, 13, 9, 0, 0, 0, time.UTC)
)

// createPoll stores a poll with four validators and two slots, changed by the
// caller. 60 + 40 + 20 + 30 makes 150, so an upgrade needs 101.
func (a *testApp) createPoll(t *testing.T, change func(*store.NewPoll)) poll.Poll {
	t.Helper()
	n := store.NewPoll{
		Title: "Test upgrade", Network: poll.Mainnet, Chain: "gnoland-1", Height: "42",
		Validators: []poll.Validator{
			{Address: "g1a", Moniker: "alpha", Power: 60}, {Address: "g1b", Moniker: "Beta", Power: 40},
			{Address: "g1c", Moniker: "gamma", Power: 20}, {Address: "g1d", Moniker: "delta", Power: 30},
		},
		Slots: []time.Time{slot1, slot2},
	}
	if change != nil {
		change(&n)
	}
	id, err := a.store.CreatePoll(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	return a.poll(t, id)
}

func (a *testApp) poll(t *testing.T, id string) poll.Poll {
	t.Helper()
	p, err := a.store.Poll(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// answer stores an answer and returns its token.
func (a *testApp) answer(t *testing.T, p poll.Poll, name, moniker string, slots ...int64) string {
	t.Helper()
	token := auth.NewToken()
	in := store.AnswerInput{Name: name, ValidatorID: idOf(t, p, moniker), SlotIDs: slots}
	if err := a.store.SaveAnswer(t.Context(), p.ID, auth.HashToken(token), in); err != nil {
		t.Fatal(err)
	}
	return token
}

// hashed hashes a password at the lowest cost, to keep tests fast.
func hashed(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func idOf(t *testing.T, p poll.Poll, moniker string) int64 {
	t.Helper()
	for _, v := range p.Validators {
		if v.Moniker == moniker {
			return v.ID
		}
	}
	t.Fatalf("no validator %q", moniker)
	return 0
}

// client is one browser: it keeps cookies and does not follow redirects.
type client struct {
	t    *testing.T
	http *http.Client
	base string
}

type response struct {
	*http.Response
	body string
}

func (a *testApp) browser(t *testing.T) *client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, base: a.url, http: &http.Client{
		Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *client) do(r *http.Request) response {
	c.t.Helper()
	resp, err := c.http.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return response{resp, string(body)}
}

func (c *client) get(path string) response {
	c.t.Helper()
	r, err := http.NewRequest(http.MethodGet, c.base+path, nil)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.do(r)
}

func (c *client) post(path string, form url.Values) response {
	c.t.Helper()
	r, err := http.NewRequest(http.MethodPost, c.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		c.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(r)
}

// follow checks that r redirects and returns the page it leads to.
func (c *client) follow(r response) response {
	c.t.Helper()
	if r.StatusCode != http.StatusSeeOther {
		c.t.Fatalf("status = %d, want a redirect; body:\n%s", r.StatusCode, r.body)
	}
	return c.get(r.Header.Get("Location"))
}

func (c *client) cookie(p poll.Poll, name string) string {
	c.t.Helper()
	u, err := url.Parse(c.base + "/p/" + p.ID)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, k := range c.http.Jar.Cookies(u) {
		if k.Name == name {
			return k.Value
		}
	}
	return ""
}

func wantStatus(t *testing.T, r response, want int) {
	t.Helper()
	if r.StatusCode != want {
		t.Errorf("%s %s: status = %d, want %d", r.Request.Method, r.Request.URL.Path, r.StatusCode, want)
	}
}

func wantText(t *testing.T, r response, texts ...string) {
	t.Helper()
	for _, text := range texts {
		// Pages escape apostrophes and quotes.
		if !strings.Contains(r.body, text) && !strings.Contains(html.UnescapeString(r.body), text) {
			t.Errorf("%s: page lacks %q", r.Request.URL.Path, text)
		}
	}
}

func wantNoText(t *testing.T, r response, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(r.body, text) {
			t.Errorf("%s: page has %q", r.Request.URL.Path, text)
		}
	}
}

// ---- Server

func TestHealthz(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	wantStatus(t, app.browser(t).get("/healthz"), http.StatusOK)
	if err := app.store.Close(); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, app.browser(t).get("/healthz"), http.StatusServiceUnavailable)
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, nil)
	for _, path := range []string{"/", "/p/" + p.ID, "/p/nope", "/admin", "/admin/new", "/static/app.css"} {
		r := app.browser(t).get(path)
		for name, want := range map[string]string{
			"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
			"Referrer-Policy":         "same-origin",
			"X-Content-Type-Options":  "nosniff",
		} {
			if got := r.Header.Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", path, name, got, want)
			}
		}
		wantNoText(t, r, "<style", " style=", "<script>")
	}
}

func TestCrossSitePostRefused(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	r, err := http.NewRequest(http.MethodPost, app.url+"/admin/polls", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	wantStatus(t, app.browser(t).do(r), http.StatusForbidden)
}

func TestUnknownPage(t *testing.T) {
	t.Parallel()
	c := newTestApp(t).browser(t)
	for _, path := range []string{"/nope", "/p/nope", "/admin/nope", "/admin/polls/nope"} {
		r := c.get(path)
		wantStatus(t, r, http.StatusNotFound)
		wantText(t, r, "Page not found")
	}
}

type noAdmin struct{}

func (noAdmin) Email(*http.Request) (string, error) { return "", errors.New("no token") }

func TestAdminNeedsIdentity(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	handler := New(Config{Store: app.store, Admins: noAdmin{}, Log: slog.New(slog.DiscardHandler)})
	for _, target := range []string{"GET /admin", "GET /admin/x", "GET /admin/new", "POST /admin/polls", "POST /admin/slots"} {
		method, path, _ := strings.Cut(target, " ")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", target, w.Code)
		}
	}
}

func TestLogsHoldNoSecrets(t *testing.T) {
	t.Parallel()
	app := newTestApp(t)
	p := app.createPoll(t, func(n *store.NewPoll) { n.PasswordHash = "x" })
	c := app.browser(t)
	u, err := url.Parse(app.url)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Jar.SetCookies(u, []*http.Cookie{{Name: "edit", Value: "COOKIESECRET"}})
	c.post("/p/"+p.ID+"/password", url.Values{"password": {"hunter2"}})
	logged := app.log.String()
	for _, want := range []string{"method=POST", "/p/{poll}/password", "status=401"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log lacks %q:\n%s", want, logged)
		}
	}
	for _, secret := range []string{"hunter2", "COOKIESECRET", p.ID} {
		if strings.Contains(logged, secret) {
			t.Errorf("log holds %q:\n%s", secret, logged)
		}
	}
}

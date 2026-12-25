// Package web serves the polls: pages, forms and static files.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

//go:embed templates static
var files embed.FS

// AdminAuth identifies the admin who sent a request.
type AdminAuth interface {
	Email(*http.Request) (string, error)
}

// Config is what the server needs from the program.
type Config struct {
	Store      *store.Store
	Admins     AdminAuth
	Networks   map[poll.Network]string // gnockpit status addresses
	HTTPClient *http.Client            // reads gnockpit; sets the timeout
	BaseURL    string                  // public address, without a trailing slash
	Local      bool                    // plain HTTP without a load balancer in front
	Log        *slog.Logger
}

const (
	maxBody     = 1 << 20
	maxTries    = 10
	triesWindow = 10 * time.Minute
)

type server struct {
	Config
	tries *auth.Limiter // password tries by poll and client address
	pages map[string]*template.Template
}

// New returns the handler of the whole site.
func New(cfg Config) http.Handler {
	s := &server{Config: cfg, tries: auth.NewLimiter(maxTries, triesWindow), pages: parsePages()}

	admin := http.NewServeMux()
	admin.HandleFunc("/", s.notFound)
	// A page shown in answer to a form stays at the form's address. Loading
	// that address again leads to the page it belongs to.
	admin.HandleFunc("GET /admin/polls/{poll}/{action...}", func(w http.ResponseWriter, r *http.Request) {
		redirectToManage(w, r, r.PathValue("poll"), "")
	})
	admin.Handle("GET /admin/polls", http.RedirectHandler("/admin/new", http.StatusSeeOther))
	admin.HandleFunc("GET /admin", s.listPolls)
	admin.HandleFunc("GET /admin/new", s.newPoll)
	admin.HandleFunc("POST /admin/polls", s.createPoll)
	admin.HandleFunc("POST /admin/slots", s.listSlots)
	admin.HandleFunc("GET /admin/polls/{poll}", s.managePoll)
	admin.HandleFunc("GET /admin/polls/{poll}/edit", s.editPoll)
	admin.HandleFunc("POST /admin/polls/{poll}/edit", s.saveDetails)
	admin.HandleFunc("POST /admin/polls/{poll}/password", s.changePassword)
	admin.HandleFunc("POST /admin/polls/{poll}/closed", s.changeClosed)
	admin.HandleFunc("POST /admin/polls/{poll}/delete", s.deletePoll)
	admin.HandleFunc("POST /admin/polls/{poll}/valset/check", s.checkValset)
	admin.HandleFunc("POST /admin/polls/{poll}/valset", s.updateValset)
	admin.HandleFunc("POST /admin/polls/{poll}/answers/{answer}/link", s.renewLink)
	admin.HandleFunc("POST /admin/polls/{poll}/answers/{answer}/delete", s.deleteAnyAnswer)

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.notFound)
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("GET /static/", cacheForever(http.FileServerFS(files)))
	mux.Handle("/admin", s.requireAdmin(admin))
	mux.Handle("/admin/", s.requireAdmin(admin))
	mux.HandleFunc("GET /p/{poll}", s.showPoll)
	mux.HandleFunc("GET /p/{poll}/{action...}", func(w http.ResponseWriter, r *http.Request) {
		redirectToPoll(w, r, r.PathValue("poll"), "")
	})
	mux.HandleFunc("POST /p/{poll}/password", s.typePassword)
	mux.HandleFunc("POST /p/{poll}/answer", s.saveAnswer)
	mux.HandleFunc("POST /p/{poll}/answer/delete", s.deleteAnswer)
	mux.HandleFunc("POST /p/{poll}/edit-link", s.openEditLink)

	return s.log(secure(http.NewCrossOriginProtection().Handler(mux)))
}

// ---- Middleware

// statusWriter remembers the status of a response.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// log writes one line per request. It names the route and not the address,
// which holds the poll's ID.
func (s *server) log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, sw := time.Now(), &statusWriter{w, http.StatusOK}
		next.ServeHTTP(sw, r)
		s.Log.InfoContext(r.Context(), "request", "method", r.Method, "route", r.Pattern, "status", sw.status, "duration", time.Since(start))
	})
}

// secure sets the headers every response needs and limits request bodies.
func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Content-Type-Options", "nosniff")
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

func (s *server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := s.Admins.Email(r); err != nil {
			s.Log.WarnContext(r.Context(), "admin refused", "reason", err)
			s.message(w, r, http.StatusUnauthorized, "Sign in needed", "Only signed-in admins can open this page.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// cacheForever suits files whose address changes with their content.
func cacheForever(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

// ---- Pages

// parsePages returns the page templates by name, each with the shared ones.
func parsePages() map[string]*template.Template {
	version := staticVersion()
	base := template.Must(template.New("").Funcs(template.FuncMap{
		"asset":    func(name string) string { return "/static/" + name + "?v=" + version },
		"blankRow": func() customRow { return customRow{} },
	}).ParseFS(files, "templates/shared/*.html"))
	pages := map[string]*template.Template{}
	for _, entry := range must(fs.ReadDir(files, "templates")) {
		if name := entry.Name(); !entry.IsDir() {
			pages[name] = template.Must(must(base.Clone()).ParseFS(files, "templates/"+name))
		}
	}
	return pages
}

// staticVersion identifies the content of the static files.
func staticVersion() string {
	hash := sha256.New()
	for _, entry := range must(fs.ReadDir(files, "static")) {
		hash.Write(must(files.ReadFile("static/" + entry.Name())))
	}
	return hex.EncodeToString(hash.Sum(nil))[:12]
}

// must is for files embedded in the program: an error is a broken build.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// render writes a page.
func (s *server) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	s.renderPart(w, r, status, name, "layout", struct {
		Zone string
		Data any
	}{viewerZone(r).String(), data})
}

// renderPart writes one template of a page.
func (s *server) renderPart(w http.ResponseWriter, r *http.Request, status int, name, part string, data any) {
	var body bytes.Buffer
	if err := s.pages[name].ExecuteTemplate(&body, part, data); err != nil {
		s.Log.ErrorContext(r.Context(), "render", "page", name, "error", err)
		http.Error(w, "Something went wrong. Try again.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Pages hold private links, and a form must not come back outdated.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, err := body.WriteTo(w); err != nil {
		s.Log.DebugContext(r.Context(), "write page", "error", err)
	}
}

func (s *server) message(w http.ResponseWriter, r *http.Request, status int, title, text string) {
	s.render(w, r, status, "message.html", struct{ Title, Text string }{title, text})
}

func (s *server) notFound(w http.ResponseWriter, r *http.Request) {
	s.message(w, r, http.StatusNotFound, "Page not found", "Check the link, or ask the organiser for a new one.")
}

// fail answers a request that an error stopped.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	case errors.Is(err, store.ErrClosed):
		s.message(w, r, http.StatusConflict, "This poll is closed", "Answers can no longer change. Its results stay visible.")
	default:
		s.Log.ErrorContext(r.Context(), "request failed", "route", r.Pattern, "error", err)
		s.message(w, r, http.StatusInternalServerError, "Something went wrong", "Nothing was changed. Try again in a moment.")
	}
}

// readForm parses the request's form, or answers that it is unusable.
func (s *server) readForm(w http.ResponseWriter, r *http.Request) bool {
	if err := r.ParseForm(); err != nil {
		s.message(w, r, http.StatusBadRequest, "Form not understood", "Go back, reload the page and try again.")
		return false
	}
	return true
}

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	s.message(w, r, http.StatusOK, "Upgrade slot poll", "Open the link of a poll to answer it. The organiser of the upgrade has it.")
}

func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.Ping(r.Context()); err != nil {
		s.Log.ErrorContext(r.Context(), "health check", "error", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	_, _ = fmt.Fprintln(w, "ok")
}

// clientAddress returns the address a request comes from. Behind the load
// balancer it is the last forwarded one: the client can write the others.
func (s *server) clientAddress(r *http.Request) string {
	if forwarded := r.Header.Values("X-Forwarded-For"); !s.Local && len(forwarded) > 0 {
		all := strings.Split(forwarded[len(forwarded)-1], ",")
		return strings.TrimSpace(all[len(all)-1])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

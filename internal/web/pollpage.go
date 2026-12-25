package web

import (
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

// maxLinkedSlots is how many slots the line above the grid links to.
const maxLinkedSlots = 4

// ---- What the page shows

type pollPage struct {
	ID, Title       string
	Closed          bool
	Need, Total     int64
	Enough          int       // slots with enough voting power
	Strongest       []slotCol // of those, the ones to link to
	Days            []dayCol
	Slots           []slotCol
	Rows            []validatorRow
	Form            *answerForm // nil on a closed poll
	Notice, Problem string
}

type dayCol struct {
	Label string
	Slots int
}

type slotCol struct {
	Time       stamp
	ID         int64
	FirstOfDay bool
	Yes        bool // in the viewer's form
	Enough     bool
	Available  share
	Segments   []segment
}

// segment is one validator in a slot's bar, measured in voting power.
type segment struct {
	Label     string
	From      int64
	Power     int64
	Separated bool // wide enough for a line at its end
}

// EndLess returns where the segment ends, less a width drawn inside it.
func (s segment) EndLess(width float64) float64 { return float64(s.From+s.Power) - width }

type share struct{ Power, Total int64 }

func (s share) Percent() string {
	return fmt.Sprintf("%.1f%%", 100*float64(s.Power)/float64(s.Total))
}

// Of returns a fraction of the total, to place marks in a bar.
func (s share) Of(numerator, denominator float64) float64 {
	return float64(s.Total) * numerator / denominator
}

type validatorRow struct {
	validatorName
	ID        int64
	Share     share
	Operators []operatorRow
	Cells     []cell
}

type operatorRow struct {
	Name  string
	Cells []cell
}

type cell struct {
	FirstOfDay bool
	Yes        int // operators who said Yes
}

// validatorName is a moniker, with a shortened address if others share it.
type validatorName struct{ Moniker, Address string }

func (n validatorName) String() string {
	if n.Address == "" {
		return n.Moniker
	}
	return n.Moniker + " (" + n.Address + ")"
}

// validatorNames returns how to show each validator, by ID.
func validatorNames(vals []poll.Validator) map[int64]validatorName {
	sharing := map[string]int{}
	for _, v := range vals {
		sharing[strings.ToLower(v.Moniker)]++
	}
	names := make(map[int64]validatorName, len(vals))
	for _, v := range vals {
		name := validatorName{Moniker: v.Moniker}
		if sharing[strings.ToLower(v.Moniker)] > 1 && len(v.Address) > 10 {
			name.Address = v.Address[:6] + "…" + v.Address[len(v.Address)-4:]
		}
		names[v.ID] = name
	}
	return names
}

func newPollPage(p poll.Poll, zone *time.Location) pollPage {
	page := pollPage{ID: p.ID, Title: p.Title, Closed: p.Closed}
	names := validatorNames(p.Validators)
	for i, slot := range p.Slots {
		col := newSlotCol(p.CountSlot(slot.ID), names)
		col.ID, col.Time = slot.ID, newStamp(slot.At, zone)
		col.FirstOfDay = i == 0 || col.Time.Day() != page.Slots[i-1].Time.Day()
		if col.FirstOfDay {
			page.Days = append(page.Days, dayCol{Label: col.Time.Day()})
		}
		page.Days[len(page.Days)-1].Slots++
		if col.Enough {
			page.Enough++
			page.Strongest = append(page.Strongest, col)
		}
		page.Slots = append(page.Slots, col)
	}
	slices.SortStableFunc(page.Strongest, func(a, b slotCol) int {
		return cmp.Compare(b.Available.Power, a.Available.Power)
	})
	page.Strongest = page.Strongest[:min(len(page.Strongest), maxLinkedSlots)]

	page.Total = p.CountSlot(0).Total
	page.Need = poll.Threshold(page.Total)
	answered, silent := p.OrderedValidators()
	for _, v := range slices.Concat(answered, silent) {
		page.Rows = append(page.Rows, page.newRow(p, v, names[v.ID]))
	}
	return page
}

func newSlotCol(count poll.Count, names map[int64]validatorName) slotCol {
	col := slotCol{Enough: count.Enough(), Available: share{count.Yes, count.Total}}
	var from int64
	for i, v := range count.Voters {
		col.Segments = append(col.Segments, segment{
			Label: fmt.Sprintf("%s: %d", names[v.ID], v.Power), From: from, Power: v.Power,
			Separated: i < len(count.Voters)-1 && 100*v.Power > 3*count.Total,
		})
		from += v.Power
	}
	return col
}

func (page pollPage) newRow(p poll.Poll, v poll.Validator, name validatorName) validatorRow {
	row := validatorRow{validatorName: name, ID: v.ID, Share: share{v.Power, page.Total}}
	for _, slot := range page.Slots {
		row.Cells = append(row.Cells, cell{FirstOfDay: slot.FirstOfDay})
	}
	for _, a := range p.AnswersOf(v.ID) {
		operator := operatorRow{Name: a.Name}
		for i, slot := range page.Slots {
			c := cell{FirstOfDay: slot.FirstOfDay}
			if a.Yes[slot.ID] {
				c.Yes = 1
				row.Cells[i].Yes++
			}
			operator.Cells = append(operator.Cells, c)
		}
		row.Operators = append(row.Operators, operator)
	}
	return row
}

// notices are the messages a redirect can ask a page to show.
var notices = map[string]string{
	"saved":   "Your answer is saved.",
	"deleted": "Your answer is deleted.",
	"changed": "The slots changed while you were answering. Check your answer.",
	"stale":   "Nothing was deleted: this answer was already deleted, or its private link was replaced.",
	"badlink": "This private link no longer works. Ask the organiser for a new one.",

	"created":     "The poll is created. Send its link to the operators.",
	"updated":     "The poll is updated.",
	"valset":      "The valset is updated.",
	"password":    "The password is changed. Everyone has to type the new one.",
	"no-password": "The password is removed.",
	"closed":      "The poll is closed.",
	"open":        "The poll is open.",
	"answer-gone": "The answer is deleted.",
	"poll-gone":   "The poll is deleted.",
}

// ---- Handlers

// showPoll serves the poll page, or the password page to a new browser.
func (s *server) showPoll(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.Poll(r.Context(), r.PathValue("poll"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !hasAccess(r, p) {
		s.askPassword(w, r, http.StatusOK, p, "")
		return
	}
	form, err := s.formOf(r, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPoll(w, r, http.StatusOK, p, form, "")
}

func (s *server) renderPoll(w http.ResponseWriter, r *http.Request, status int, p poll.Poll, form answerForm, problem string) {
	page := newPollPage(p, viewerZone(r))
	page.Problem = problem
	if problem == "" {
		page.Notice = notices[r.URL.Query().Get("notice")]
	}
	if !p.Closed {
		form.complete(s.BaseURL, p)
		form.Unsaved = problem != ""
		page.Form = &form
		for i := range page.Slots {
			page.Slots[i].Yes = form.Yes[page.Slots[i].ID]
		}
	}
	s.render(w, r, status, "poll.html", page)
}

// openedPoll returns the poll a form is sent to. It answers the request itself
// when the poll does not exist or the browser has not typed its password.
func (s *server) openedPoll(w http.ResponseWriter, r *http.Request) (poll.Poll, bool) {
	p, err := s.Store.Poll(r.Context(), r.PathValue("poll"))
	if err != nil {
		s.fail(w, r, err)
		return poll.Poll{}, false
	}
	if !hasAccess(r, p) {
		s.askPassword(w, r, http.StatusUnauthorized, p, "Nothing was saved. Type the password to go on.")
		return poll.Poll{}, false
	}
	return p, s.readForm(w, r)
}

// ---- Password

func hasAccess(r *http.Request, p poll.Poll) bool {
	if p.PasswordHash == "" {
		return true
	}
	cookie, err := r.Cookie("access")
	return err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(p.AccessToken)) == 1
}

// askPassword shows nothing about the poll. It keeps the token of a private
// link through a wrong password.
func (s *server) askPassword(w http.ResponseWriter, r *http.Request, status int, p poll.Poll, problem string) {
	s.render(w, r, status, "password.html", struct{ ID, Edit, Problem string }{p.ID, r.PostForm.Get("edit"), problem})
}

func (s *server) typePassword(w http.ResponseWriter, r *http.Request) {
	p, err := s.Store.Poll(r.Context(), r.PathValue("poll"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.readForm(w, r) {
		return
	}
	if p.PasswordHash != "" {
		key := p.ID + " " + s.clientAddress(r)
		if !s.tries.Try(key) {
			s.askPassword(w, r, http.StatusTooManyRequests, p, "Too many tries. Wait ten minutes, then try again.")
			return
		}
		if !auth.CheckPassword(p.PasswordHash, r.PostForm.Get("password")) {
			s.askPassword(w, r, http.StatusUnauthorized, p, "Wrong password. Try again.")
			return
		}
		s.tries.Reset(key)
		s.setCookie(w, p.ID, "access", p.AccessToken)
	}
	if token := r.PostForm.Get("edit"); token != "" {
		s.holdAnswer(w, r, p.ID, token)
		return
	}
	redirectToPoll(w, r, p.ID, "")
}

const year = 365 * 24 * 60 * 60

// setCookie stores a poll's secret in the browser, or removes it if value is
// empty.
func (s *server) setCookie(w http.ResponseWriter, pollID, name, value string) {
	age := year
	if value == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/p/" + pollID, MaxAge: age,
		HttpOnly: true, Secure: !s.Local, SameSite: http.SameSiteLaxMode,
	})
}

func redirectToPoll(w http.ResponseWriter, r *http.Request, pollID, notice string) {
	target := "/p/" + pollID
	if notice != "" {
		target += "?notice=" + notice
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// slotsKey identifies the slots a form was filled for.
func slotsKey(slots []poll.Slot) string {
	hash := sha256.New()
	for _, slot := range slots {
		_, _ = fmt.Fprintln(hash, slot.ID)
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

// answerOf returns the answer a token gives access to; found is false when
// there is none.
func (s *server) answerOf(r *http.Request, pollID, token string) (a poll.Answer, found bool, err error) {
	if !auth.ValidToken(token) {
		return poll.Answer{}, false, nil
	}
	a, err = s.Store.AnswerByToken(r.Context(), pollID, auth.HashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return poll.Answer{}, false, nil
	}
	return a, err == nil, err
}

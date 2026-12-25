package web

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
	"slotpoll/internal/valset"
)

// ---- Page

type managePage struct {
	ID, Title, Link string
	Version         string // of what the page shows
	Closed          bool
	HasPassword     bool
	Network, Valset string
	ValsetAt        stamp
	Rows            []customRow // nil for a network's valset
	Diff            *valsetDiff
	Answers         []answerLine
	NewLink         *newLink
	Notice, Problem string
}

// valsetDiff is how the network's valset differs from the poll's.
type valsetDiff struct {
	Fingerprint string // of the valset the changes lead to
	Lines       []diffLine
}

type diffLine struct{ Label, Text string }

type answerLine struct {
	ID        int64
	Name      string
	Validator validatorName
	Counted   bool
	At        stamp
}

type newLink struct{ Name, Link string }

func (s *server) newManagePage(p poll.Poll, zone *time.Location) managePage {
	active := activeOf(p)
	page := managePage{
		ID: p.ID, Version: p.Version(), Title: p.Title, Link: s.BaseURL + "/p/" + p.ID, Closed: p.Closed, HasPassword: p.PasswordHash != "",
		Network: networkLabels[p.Network], Valset: describeValset(active), ValsetAt: newStamp(p.ValsetAt, zone),
	}
	if p.Network == poll.Custom {
		for _, v := range active {
			page.Rows = append(page.Rows, customRow{fmt.Sprint(v.ID), v.Moniker, fmt.Sprint(v.Power)})
		}
	}
	names := validatorNames(p.Validators)
	answers := slices.Clone(p.Answers)
	slices.SortStableFunc(answers, func(a, b poll.Answer) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	for _, a := range answers {
		counted := slices.ContainsFunc(active, func(v poll.Validator) bool { return v.ID == a.ValidatorID })
		page.Answers = append(page.Answers, answerLine{a.ID, a.Name, names[a.ValidatorID], counted, newStamp(a.UpdatedAt, zone)})
	}
	return page
}

func activeOf(p poll.Poll) []poll.Validator {
	return slices.DeleteFunc(slices.Clone(p.Validators), func(v poll.Validator) bool { return !v.Active })
}

// managed returns the poll a request is about and its page. It answers the
// request itself when there is none.
func (s *server) managed(w http.ResponseWriter, r *http.Request) (poll.Poll, managePage, bool) {
	p, err := s.Store.Poll(r.Context(), r.PathValue("poll"))
	if err != nil {
		s.fail(w, r, err)
		return poll.Poll{}, managePage{}, false
	}
	return p, s.newManagePage(p, viewerZone(r)), s.readForm(w, r)
}

func (s *server) managePoll(w http.ResponseWriter, r *http.Request) {
	if _, page, ok := s.managed(w, r); ok {
		page.Notice = notices[r.URL.Query().Get("notice")]
		s.render(w, r, http.StatusOK, "admin_manage.html", page)
	}
}

// refuse shows the manage page with the reason nothing was changed.
func (s *server) refuse(w http.ResponseWriter, r *http.Request, page managePage, problem string) {
	page.Problem = problem
	s.render(w, r, http.StatusUnprocessableEntity, "admin_manage.html", page)
}

// refuseStale shows the poll as it is to an admin whose page was outdated.
func (s *server) refuseStale(w http.ResponseWriter, r *http.Request) {
	if _, page, ok := s.managed(w, r); ok {
		page.Problem = changedMeanwhile
		s.render(w, r, http.StatusConflict, "admin_manage.html", page)
	}
}

// finish ends a change: back to the manage page, or to an error.
func (s *server) finish(w http.ResponseWriter, r *http.Request, err error, pollID, notice string) {
	if errors.Is(err, store.ErrChanged) {
		s.refuseStale(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirectToManage(w, r, pollID, notice)
}

func redirectToManage(w http.ResponseWriter, r *http.Request, pollID, notice string) {
	target := "/admin/polls/" + pollID
	if notice != "" {
		target += "?notice=" + notice
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// ---- Confirmation

// confirmation asks before a change that loses something. Its form sends the
// same request again, with confirm=yes.
type confirmation struct {
	Title, Text  string
	Lines        []string
	Action, Back string
	Button       string
	Fields       url.Values
}

func isConfirmed(r *http.Request) bool { return r.PostForm.Get("confirm") == "yes" }

func (s *server) confirm(w http.ResponseWriter, r *http.Request, c confirmation) {
	c.Action, c.Back = r.URL.Path, "/admin/polls/"+r.PathValue("poll")
	c.Fields = maps.Clone(r.PostForm)
	if c.Fields == nil {
		c.Fields = url.Values{}
	}
	c.Fields.Set("confirm", "yes")
	s.render(w, r, http.StatusOK, "admin_confirm.html", c)
}

// ---- Title and slots

func (s *server) editPoll(w http.ResponseWriter, r *http.Request) {
	if p, _, ok := s.managed(w, r); ok {
		s.renderPollForm(w, r, http.StatusOK, editForm(p))
	}
}

// editForm is the form of a poll as it is stored.
func editForm(p poll.Poll) pollForm {
	form := pollForm{ID: p.ID, Seen: p.Version(), Title: p.Title, Picker: slotPicker{Zone: "UTC"}}
	for _, slot := range p.Slots {
		form.Picker.Keep = append(form.Picker.Keep, slot.At.Format(time.RFC3339))
	}
	return form
}

// changedMeanwhile tells an admin that saving would have undone someone else's
// change.
const changedMeanwhile = "Someone changed this poll while you were editing it. Nothing was saved. This is the poll as it is: make your changes again."

func (s *server) saveDetails(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.managed(w, r)
	if !ok {
		return
	}
	seen := r.PostForm.Get("seen")
	refuseStale := func(p poll.Poll) {
		form := editForm(p)
		form.Problems = []string{changedMeanwhile}
		s.renderPollForm(w, r, http.StatusConflict, form)
	}
	if seen != p.Version() {
		refuseStale(p)
		return
	}
	title := strings.TrimSpace(r.PostForm.Get("title"))
	slots, problems := readSlots(r.PostForm)
	if problems = append(problems, checkDetails(title, slots, p.Slots)...); len(problems) > 0 {
		form := formFrom(r.PostForm)
		form.ID, form.Problems = p.ID, problems
		s.renderPollForm(w, r, http.StatusUnprocessableEntity, form)
		return
	}
	if lost := lostAnswers(p, slots, viewerZone(r)); len(lost) > 0 && !isConfirmed(r) {
		s.confirm(w, r, confirmation{
			Title: "Remove slots that have answers?", Text: "Removing these slots deletes what operators answered for them.",
			Lines: lost, Button: "Remove the slots",
		})
		return
	}
	err := s.Store.UpdateDetails(r.Context(), p.ID, seen, title, slots)
	if errors.Is(err, store.ErrChanged) {
		if p, _, ok := s.managed(w, r); ok {
			refuseStale(p)
		}
		return
	}
	s.finish(w, r, err, p.ID, "updated")
}

// lostAnswers describes the slots with a Yes that are not in slots.
func lostAnswers(p poll.Poll, slots []time.Time, zone *time.Location) (lost []string) {
	for _, slot := range p.Slots {
		if slices.ContainsFunc(slots, slot.At.Equal) {
			continue
		}
		yes := 0
		for _, a := range p.Answers {
			if a.Yes[slot.ID] {
				yes++
			}
		}
		if yes > 0 {
			lost = append(lost, fmt.Sprintf("%s: %s said Yes", newStamp(slot.At, zone), plural(yes, "operator")))
		}
	}
	return lost
}

// ---- Valset

func (s *server) checkValset(w http.ResponseWriter, r *http.Request) {
	p, page, ok := s.managed(w, r)
	if !ok {
		return
	}
	snapshot, err := valset.Fetch(r.Context(), s.HTTPClient, s.Networks[p.Network])
	if err != nil {
		s.refuse(w, r, page, problemText(err))
		return
	}
	s.showChanges(w, r, p, page, snapshot.Validators, "")
}

// showChanges asks to confirm a new valset, or says that nothing changed.
func (s *server) showChanges(w http.ResponseWriter, r *http.Request, p poll.Poll, page managePage, vals []poll.Validator, notice string) {
	page.Notice = notice
	if changes := valset.Compare(p.Validators, vals); changes.Empty() {
		page.Notice = "No changes: the poll has the current valset."
	} else {
		page.Diff = &valsetDiff{valset.Fingerprint(vals), describeChanges(p, changes)}
	}
	s.render(w, r, http.StatusOK, "admin_manage.html", page)
}

func describeChanges(p poll.Poll, c valset.Changes) (lines []diffLine) {
	for _, v := range c.Added {
		lines = append(lines, diffLine{"Added", fmt.Sprintf("%s, %d voting power", v.Moniker, v.Power)})
	}
	for _, v := range c.Removed {
		text := fmt.Sprintf("%s, %d voting power", v.Moniker, v.Power)
		switch n := len(p.AnswersOf(v.ID)); n {
		case 0:
		case 1:
			text += ". Its 1 operator's answer stops counting."
		default:
			text += fmt.Sprintf(". Its %d operators' answers stop counting.", n)
		}
		lines = append(lines, diffLine{"Removed", text})
	}
	for _, v := range c.Renamed {
		lines = append(lines, diffLine{"Renamed", v.Old + " is now " + v.New})
	}
	for _, v := range c.Power {
		lines = append(lines, diffLine{"Power changed", fmt.Sprintf("%s, from %d to %d", v.Validator.Moniker, v.Old, v.Validator.Power)})
	}
	total := fmt.Sprintf("Still %d.", c.NewTotal)
	if c.OldTotal != c.NewTotal {
		total = fmt.Sprintf("From %d to %d. An upgrade needs %d instead of %d.", c.OldTotal, c.NewTotal, poll.Threshold(c.NewTotal), poll.Threshold(c.OldTotal))
	}
	return append(lines, diffLine{"Total", total})
}

func (s *server) updateValset(w http.ResponseWriter, r *http.Request) {
	p, page, ok := s.managed(w, r)
	if !ok {
		return
	}
	if p.Network == poll.Custom {
		s.updateCustomValset(w, r, p, page)
		return
	}
	snapshot, err := valset.Fetch(r.Context(), s.HTTPClient, s.Networks[p.Network])
	if err != nil {
		s.refuse(w, r, page, problemText(err))
		return
	}
	if valset.Fingerprint(snapshot.Validators) != r.PostForm.Get("fingerprint") {
		s.showChanges(w, r, p, page, snapshot.Validators, "The valset changed again. Check the new changes.")
		return
	}
	err = s.Store.UpdateValset(r.Context(), p.ID, p.Version(), snapshot.Chain, snapshot.Height, snapshot.Validators)
	s.finish(w, r, err, p.ID, "valset")
}

func (s *server) updateCustomValset(w http.ResponseWriter, r *http.Request, p poll.Poll, page managePage) {
	seen := r.PostForm.Get("seen")
	if seen != p.Version() {
		s.refuseStale(w, r)
		return
	}
	page.Rows = readRows(r.PostForm)
	vals, err := customValset(page.Rows)
	if err != nil {
		s.refuse(w, r, page, problemText(err))
		return
	}
	var silenced []string
	for _, v := range activeOf(p) {
		// One removed and typed again keeps its answers.
		if slices.ContainsFunc(vals, func(n poll.Validator) bool {
			return n.ID == v.ID || n.ID == 0 && strings.EqualFold(n.Moniker, v.Moniker)
		}) {
			continue
		}
		var operators []string
		for _, a := range p.AnswersOf(v.ID) {
			operators = append(operators, a.Name)
		}
		if len(operators) > 0 {
			silenced = append(silenced, v.Moniker+": "+strings.Join(operators, ", "))
		}
	}
	if len(silenced) > 0 && !isConfirmed(r) {
		s.confirm(w, r, confirmation{
			Title: "Remove validators that have answers?", Text: "The answers of these operators stop counting. They count again if you add the validator back.",
			Lines: silenced, Button: "Update valset",
		})
		return
	}
	err = s.Store.UpdateValset(r.Context(), p.ID, seen, "", "", vals)
	if errors.Is(err, store.ErrNotInValset) {
		s.refuse(w, r, page, "This valset does not match the poll. Reload the page and try again.")
		return
	}
	s.finish(w, r, err, p.ID, "valset")
}

// ---- Password, status and deletion

func (s *server) changePassword(w http.ResponseWriter, r *http.Request) {
	p, page, ok := s.managed(w, r)
	if !ok {
		return
	}
	if r.PostForm.Get("remove") == "yes" {
		s.finish(w, r, s.Store.SetPassword(r.Context(), p.ID, ""), p.ID, "no-password")
		return
	}
	password := r.PostForm.Get("password")
	if password == "" {
		s.refuse(w, r, page, "Type the new password.")
		return
	}
	hash, err := hashChosen(password)
	if err != nil {
		s.refuse(w, r, page, problemText(err))
		return
	}
	s.finish(w, r, s.Store.SetPassword(r.Context(), p.ID, hash), p.ID, "password")
}

func (s *server) changeClosed(w http.ResponseWriter, r *http.Request) {
	if !s.readForm(w, r) {
		return
	}
	closed, notice := r.PostForm.Get("closed") == "yes", "open"
	if closed {
		notice = "closed"
	}
	id := r.PathValue("poll")
	s.finish(w, r, s.Store.SetClosed(r.Context(), id, closed), id, notice)
}

func (s *server) deletePoll(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.managed(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		s.confirm(w, r, confirmation{
			Title: "Delete this poll?", Text: fmt.Sprintf("%q and its %s are deleted for good.", p.Title, plural(len(p.Answers), "answer")),
			Button: "Delete poll",
		})
		return
	}
	if err := s.Store.DeletePoll(r.Context(), p.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin?notice=poll-gone", http.StatusSeeOther)
}

// ---- Answers

// managedAnswer returns the answer a request is about, with its poll and page.
func (s *server) managedAnswer(w http.ResponseWriter, r *http.Request) (p poll.Poll, page managePage, line answerLine, ok bool) {
	if p, page, ok = s.managed(w, r); !ok {
		return p, page, line, false
	}
	id := parseID(r.PathValue("answer"))
	i := slices.IndexFunc(page.Answers, func(a answerLine) bool { return a.ID == id })
	if i < 0 {
		s.notFound(w, r)
		return p, page, line, false
	}
	return p, page, page.Answers[i], true
}

func (s *server) renewLink(w http.ResponseWriter, r *http.Request) {
	p, page, line, ok := s.managedAnswer(w, r)
	if !ok {
		return
	}
	token := auth.NewToken()
	if err := s.Store.SetAnswerToken(r.Context(), p.ID, line.ID, auth.HashToken(token)); err != nil {
		s.fail(w, r, err)
		return
	}
	page.NewLink = &newLink{line.Name, page.Link + "#edit=" + token}
	s.render(w, r, http.StatusOK, "admin_manage.html", page)
}

func (s *server) deleteAnyAnswer(w http.ResponseWriter, r *http.Request) {
	p, _, line, ok := s.managedAnswer(w, r)
	if !ok {
		return
	}
	if !isConfirmed(r) {
		s.confirm(w, r, confirmation{
			Title: "Delete this answer?", Text: fmt.Sprintf("The answer of %s for %s is deleted for good.", line.Name, line.Validator),
			Button: "Delete answer",
		})
		return
	}
	s.finish(w, r, s.Store.DeleteAnswer(r.Context(), p.ID, line.ID), p.ID, "answer-gone")
}

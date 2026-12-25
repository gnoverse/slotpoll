package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
)

// answerForm is the form of the viewer's own answer.
type answerForm struct {
	Token       string // what will let this browser edit the answer
	Name        string
	ValidatorID int64
	Yes         map[int64]bool // by slot ID
	Saved       bool           // the token already holds an answer
	Unsaved     bool           // the form holds refused changes

	// Set by complete.
	Seen    string // the slots shown
	Link    string // private link, once saved
	Gone    string // the validator chosen earlier, if it left the valset
	Choices []validatorChoice
}

type validatorChoice struct {
	ID       int64
	Name     validatorName
	Selected bool
}

// complete adds what the form shows about the poll.
func (f *answerForm) complete(baseURL string, p poll.Poll) {
	f.Seen = slotsKey(p.Slots)
	if f.Saved {
		f.Link = baseURL + "/p/" + p.ID + "#edit=" + f.Token
	}
	names := validatorNames(p.Validators)
	for _, v := range p.Validators {
		selected := v.ID == f.ValidatorID
		if v.Active {
			f.Choices = append(f.Choices, validatorChoice{v.ID, names[v.ID], selected})
		} else if selected {
			f.Gone = v.Moniker
		}
	}
	slices.SortFunc(f.Choices, func(a, b validatorChoice) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name.String()), strings.ToLower(b.Name.String())), cmp.Compare(a.ID, b.ID))
	})
}

// HasChoice reports whether the form's validator is in the valset.
func (f *answerForm) HasChoice() bool {
	return slices.ContainsFunc(f.Choices, func(c validatorChoice) bool { return c.Selected })
}

// formOf returns the form of the answer this browser holds, or an empty one.
// An empty form gets its token before it is sent, so that sending it twice
// saves one answer.
func (s *server) formOf(r *http.Request, p poll.Poll) (answerForm, error) {
	if cookie, err := r.Cookie("edit"); err == nil {
		a, found, err := s.answerOf(r, p.ID, cookie.Value)
		if err != nil {
			return answerForm{}, err
		}
		if found {
			return answerForm{Token: cookie.Value, Name: a.Name, ValidatorID: a.ValidatorID, Yes: a.Yes, Saved: true}, nil
		}
	}
	return answerForm{Token: auth.NewToken()}, nil
}

func (s *server) saveAnswer(w http.ResponseWriter, r *http.Request) {
	p, ok := s.openedPoll(w, r)
	if !ok {
		return
	}
	token := r.PostForm.Get("token")
	if !auth.ValidToken(token) {
		s.message(w, r, http.StatusBadRequest, "Form not understood", "Go back, reload the page and try again.")
		return
	}
	form := answerForm{Token: token, Name: r.PostForm.Get("name"), Yes: map[int64]bool{}}
	form.ValidatorID = parseID(r.PostForm.Get("validator"))
	slotsChanged := r.PostForm.Get("seen") != slotsKey(p.Slots)
	var slots []int64
	for _, value := range r.PostForm["slot"] {
		slots = append(slots, parseID(value))
		form.Yes[parseID(value)] = true
	}

	held, err := s.formOf(r, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, saved, err := s.answerOf(r, p.ID, token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	form.Saved = saved

	problem := form.problem()
	if problem == "" && held.Saved && !saved {
		// The page was opened before this browser got its answer. The form shown
		// again edits that answer.
		form.Token, form.Saved = held.Token, true
		problem = fmt.Sprintf("This browser already has an answer, as %s for %s. Save again to replace it, or use a private window to answer for another validator.",
			held.Name, validatorNames(p.Validators)[held.ValidatorID])
	}
	if problem == "" {
		in := store.AnswerInput{Name: form.Name, ValidatorID: form.ValidatorID, SlotIDs: slots}
		err := s.Store.SaveAnswer(r.Context(), p.ID, auth.HashToken(token), in)
		switch {
		case errors.Is(err, store.ErrNameTaken):
			problem = fmt.Sprintf("Someone already answered as %s for %s. If that was you, open your private link.",
				strings.TrimSpace(form.Name), validatorNames(p.Validators)[form.ValidatorID])
		case errors.Is(err, store.ErrNotInValset):
			problem = "The validator you chose is no longer in the valset. Choose another one."
		case err != nil:
			s.fail(w, r, err)
			return
		}
	}
	if problem != "" {
		if slotsChanged {
			problem += " " + notices["changed"]
		}
		s.renderPoll(w, r, http.StatusUnprocessableEntity, p, form, problem)
		return
	}

	s.setCookie(w, p.ID, "edit", token)
	notice := "saved"
	if slotsChanged {
		notice = "changed"
	}
	redirectToPoll(w, r, p.ID, notice)
}

// problem returns what the operator has to correct, if anything.
func (f *answerForm) problem() string {
	name := strings.TrimSpace(f.Name)
	switch {
	case name == "":
		return "Enter your name."
	case utf8.RuneCountInString(name) > poll.MaxName:
		return fmt.Sprintf("Shorten your name to %d characters.", poll.MaxName)
	case f.ValidatorID == 0:
		return "Choose the validator you operate."
	}
	return ""
}

// parseID returns a stored ID, or 0, which none has, if s is not one.
func parseID(s string) int64 {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func (s *server) deleteAnswer(w http.ResponseWriter, r *http.Request) {
	p, ok := s.openedPoll(w, r)
	if !ok {
		return
	}
	token, notice := r.PostForm.Get("token"), "deleted"
	err := s.Store.DeleteAnswerByToken(r.Context(), p.ID, auth.HashToken(token))
	switch {
	case errors.Is(err, store.ErrNotFound):
		notice = "stale"
	case err != nil:
		s.fail(w, r, err)
		return
	}
	// The browser may hold another answer than the one of an old page.
	if cookie, err := r.Cookie("edit"); err == nil && cookie.Value == token {
		s.setCookie(w, p.ID, "edit", "")
	}
	redirectToPoll(w, r, p.ID, notice)
}

func (s *server) openEditLink(w http.ResponseWriter, r *http.Request) {
	if p, ok := s.openedPoll(w, r); ok {
		s.holdAnswer(w, r, p.ID, r.PostForm.Get("token"))
	}
}

// holdAnswer gives the browser the answer of a private link and opens the poll.
func (s *server) holdAnswer(w http.ResponseWriter, r *http.Request, pollID, token string) {
	_, found, err := s.answerOf(r, pollID, token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		redirectToPoll(w, r, pollID, "badlink")
		return
	}
	s.setCookie(w, pollID, "edit", token)
	redirectToPoll(w, r, pollID, "")
}

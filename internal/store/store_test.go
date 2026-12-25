package store

import (
	"errors"
	"path/filepath"
	"slotpoll/internal/poll"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var (
	slotA = time.Date(2027, 1, 12, 14, 0, 0, 0, time.UTC)
	slotB = time.Date(2027, 1, 12, 16, 0, 0, 0, time.UTC)
	slotC = time.Date(2027, 1, 13, 9, 0, 0, 0, time.UTC)
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func newPoll() NewPoll {
	return NewPoll{
		Title: "Mainnet upgrade", Network: poll.Mainnet, Chain: "gnoland-1", Height: "42",
		Validators: []poll.Validator{
			{Address: "g1a", Moniker: "alpha", Power: 60, Active: true},
			{Address: "g1b", Moniker: "beta", Power: 40, Active: true},
		},
		Slots: []time.Time{slotB, slotA},
	}
}

func create(t *testing.T, s *Store, n NewPoll) poll.Poll {
	t.Helper()
	id, err := s.CreatePoll(t.Context(), n)
	if err != nil {
		t.Fatalf("CreatePoll: %v", err)
	}
	return load(t, s, id)
}

func load(t *testing.T, s *Store, id string) poll.Poll {
	t.Helper()
	p, err := s.Poll(t.Context(), id)
	if err != nil {
		t.Fatalf("Poll(%q): %v", id, err)
	}
	return p
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: error = %v, want %v", what, got, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func validator(t *testing.T, p poll.Poll, moniker string) poll.Validator {
	t.Helper()
	for _, v := range p.Validators {
		if v.Moniker == moniker {
			return v
		}
	}
	t.Fatalf("no validator %q in %+v", moniker, p.Validators)
	return poll.Validator{}
}

func TestPollRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(t.Context(), path)
	must(t, err)
	n := newPoll()
	n.PasswordHash = "hash"
	before := create(t, s, n)
	other := create(t, s, n)
	must(t, s.Close())

	s, err = Open(t.Context(), path)
	must(t, err)
	defer func() { must(t, s.Close()) }()
	after := load(t, s, before.ID)
	if diff := cmp.Diff(before, after); diff != "" {
		t.Errorf("poll changed after reopening (-before +after):\n%s", diff)
	}
	if len(before.ID) < 16 || before.ID == other.ID {
		t.Errorf("IDs %q and %q: want 16 characters or more, and different", before.ID, other.ID)
	}
	if after.Title != n.Title || after.Network != poll.Mainnet || after.Chain != "gnoland-1" || after.Height != "42" || after.PasswordHash != "hash" || after.AccessToken == "" {
		t.Errorf("poll fields not kept: %+v", after)
	}
	if len(after.Slots) != 2 || !after.Slots[0].At.Equal(slotA) || !after.Slots[1].At.Equal(slotB) {
		t.Errorf("slots = %+v, want %v then %v", after.Slots, slotA, slotB)
	}
	all, err := s.Polls(t.Context())
	must(t, err)
	if len(all) != 2 || all[0].ID != other.ID {
		t.Errorf("Polls returned %d polls, first %q; want 2, newest %q first", len(all), all[0].ID, other.ID)
	}
}

func TestCreatePollEnforcesLimits(t *testing.T) {
	s := openStore(t)
	for name, change := range map[string]func(*NewPoll){
		"no validators": func(n *NewPoll) { n.Validators = nil },
		"zero power":    func(n *NewPoll) { n.Validators[0].Power = 0 },
		"huge power":    func(n *NewPoll) { n.Validators[0].Power = poll.MaxPower + 1 },
		"too many":      func(n *NewPoll) { n.Validators = make([]poll.Validator, poll.MaxValidators+1) },
	} {
		n := newPoll()
		change(&n)
		if _, err := s.CreatePoll(t.Context(), n); err == nil {
			t.Errorf("%s: poll created, want an error", name)
		}
	}
}

func version(t *testing.T, s *Store, id string) string {
	t.Helper()
	return load(t, s, id).Version()
}

func TestUpdateDetailsKeepsSlotIDs(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	must(t, s.UpdateDetails(t.Context(), p.ID, version(t, s, p.ID), "New title", []time.Time{slotC, slotB}))
	got := load(t, s, p.ID)
	if got.Title != "New title" || len(got.Slots) != 2 {
		t.Fatalf("got title %q and %d slots", got.Title, len(got.Slots))
	}
	if got.Slots[0] != p.Slots[1] || !got.Slots[1].At.Equal(slotC) {
		t.Errorf("slots = %+v, want B with its ID %d, then C", got.Slots, p.Slots[1].ID)
	}
}

func TestUpdateValsetByAddress(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	beta := validator(t, p, "beta")

	must(t, s.UpdateValset(t.Context(), p.ID, version(t, s, p.ID), "gnoland-1", "43", []poll.Validator{{Address: "g1a", Moniker: "alpha", Power: 60}}))
	got := load(t, s, p.ID)
	if v := validator(t, got, "beta"); v.Active || v.ID != beta.ID {
		t.Errorf("removed validator = %+v, want it inactive with ID %d", v, beta.ID)
	}
	if got.Height != "43" {
		t.Errorf("height = %q, want 43", got.Height)
	}

	must(t, s.UpdateValset(t.Context(), p.ID, version(t, s, p.ID), "gnoland-1", "44", []poll.Validator{
		{Address: "g1a", Moniker: "alpha", Power: 60}, {Address: "g1b", Moniker: "beta-2", Power: 70},
	}))
	want := poll.Validator{ID: beta.ID, Address: "g1b", Moniker: "beta-2", Power: 70, Active: true}
	if v := validator(t, load(t, s, p.ID), "beta-2"); v != want {
		t.Errorf("returning validator = %+v, want %+v", v, want)
	}
}

func TestUpdateValsetCustom(t *testing.T) {
	s := openStore(t)
	n := newPoll()
	n.Network = poll.Custom
	n.Validators = []poll.Validator{{Moniker: "alpha", Power: 60}, {Moniker: "beta", Power: 40}}
	p, foreign := create(t, s, n), create(t, s, n)
	alpha, beta := validator(t, p, "alpha"), validator(t, p, "beta")

	// alpha is renamed and beta removed.
	must(t, s.UpdateValset(t.Context(), p.ID, version(t, s, p.ID), "", "", []poll.Validator{{ID: alpha.ID, Moniker: "omega", Power: 61}}))
	if v := validator(t, load(t, s, p.ID), "omega"); v.ID != alpha.ID || v.Power != 61 {
		t.Errorf("renamed validator = %+v, want ID %d and power 61", v, alpha.ID)
	}
	// beta comes back as a new row.
	must(t, s.UpdateValset(t.Context(), p.ID, version(t, s, p.ID), "", "", []poll.Validator{{ID: alpha.ID, Moniker: "omega", Power: 61}, {Moniker: "BETA", Power: 5}}))
	if v := validator(t, load(t, s, p.ID), "BETA"); v.ID != beta.ID || !v.Active {
		t.Errorf("returning validator = %+v, want it active with ID %d", v, beta.ID)
	}
	err := s.UpdateValset(t.Context(), p.ID, version(t, s, p.ID), "", "", []poll.Validator{{ID: validator(t, foreign, "alpha").ID, Moniker: "x", Power: 1}})
	wantErr(t, "validator of another poll", err, ErrNotInValset)
}

func TestSetPasswordReplacesAccessToken(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	must(t, s.SetPassword(t.Context(), p.ID, "new"))
	got := load(t, s, p.ID)
	if got.PasswordHash != "new" || got.AccessToken == p.AccessToken || got.AccessToken == "" {
		t.Errorf("hash %q, token %q (was %q)", got.PasswordHash, got.AccessToken, p.AccessToken)
	}
}

func TestSetClosed(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	for _, closed := range []bool{true, false} {
		must(t, s.SetClosed(t.Context(), p.ID, closed))
		if got := load(t, s, p.ID).Closed; got != closed {
			t.Errorf("Closed = %v, want %v", got, closed)
		}
	}
}

func TestDeletePollAndUnknownPoll(t *testing.T) {
	s, ctx := openStore(t), t.Context()
	p := create(t, s, newPoll())
	must(t, s.DeletePoll(ctx, p.ID))
	_, err := s.Poll(ctx, p.ID)
	wantErr(t, "Poll", err, ErrNotFound)
	_, err = s.AnswerByToken(ctx, p.ID, "t")
	wantErr(t, "AnswerByToken", err, ErrNotFound)
	for name, err := range map[string]error{
		"UpdateDetails":       s.UpdateDetails(ctx, p.ID, "", "x", []time.Time{slotA}),
		"SetPassword":         s.SetPassword(ctx, p.ID, "x"),
		"SetClosed":           s.SetClosed(ctx, p.ID, true),
		"UpdateValset":        s.UpdateValset(ctx, p.ID, "", "", "", newPoll().Validators),
		"DeletePoll":          s.DeletePoll(ctx, p.ID),
		"SaveAnswer":          s.SaveAnswer(ctx, p.ID, "t", AnswerInput{Name: "x", ValidatorID: 1}),
		"DeleteAnswerByToken": s.DeleteAnswerByToken(ctx, p.ID, "t"),
		"DeleteAnswer":        s.DeleteAnswer(ctx, p.ID, 1),
		"SetAnswerToken":      s.SetAnswerToken(ctx, p.ID, 1, "t"),
	} {
		wantErr(t, name, err, ErrNotFound)
	}
}

func TestPing(t *testing.T) {
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	must(t, err)
	must(t, s.Ping(t.Context()))
	must(t, s.Close())
	if err := s.Ping(t.Context()); err == nil {
		t.Error("Ping on a closed store: no error")
	}
}

// ---- Answers

func save(t *testing.T, s *Store, p poll.Poll, token, name, moniker string, slots ...int64) {
	t.Helper()
	must(t, s.SaveAnswer(t.Context(), p.ID, token, AnswerInput{Name: name, ValidatorID: validator(t, p, moniker).ID, SlotIDs: slots}))
}

func TestSaveAnswerTwiceKeepsOne(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	save(t, s, p, "t1", "Alex", "alpha", p.Slots[0].ID)
	save(t, s, p, "t1", "Alex", "alpha", p.Slots[0].ID)
	if got := load(t, s, p.ID).Answers; len(got) != 1 || got[0].Name != "Alex" || !got[0].Yes[p.Slots[0].ID] {
		t.Fatalf("answers = %+v, want one from Alex with slot 1", got)
	}
	save(t, s, p, "t1", " Sam ", "beta", p.Slots[1].ID)
	got, err := s.AnswerByToken(t.Context(), p.ID, "t1")
	must(t, err)
	if got.Name != "Sam" || got.ValidatorID != validator(t, p, "beta").ID || got.Yes[p.Slots[0].ID] || !got.Yes[p.Slots[1].ID] {
		t.Errorf("edited answer = %+v, want Sam on beta with slot 2 only", got)
	}
}

func TestSaveAnswerNameTaken(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	save(t, s, p, "t1", "Élodie", "alpha")
	err := s.SaveAnswer(t.Context(), p.ID, "t2", AnswerInput{Name: " éLODIE ", ValidatorID: validator(t, p, "alpha").ID})
	wantErr(t, "same name, same validator", err, ErrNameTaken)
	save(t, s, p, "t2", "élodie", "beta")
	err = s.SaveAnswer(t.Context(), p.ID, "t2", AnswerInput{Name: "élodie", ValidatorID: validator(t, p, "alpha").ID})
	wantErr(t, "moving to a validator where the name is used", err, ErrNameTaken)
}

func TestSaveAnswerIgnoresUnknownSlots(t *testing.T) {
	s := openStore(t)
	p, other := create(t, s, newPoll()), create(t, s, newPoll())
	must(t, s.UpdateDetails(t.Context(), p.ID, version(t, s, p.ID), p.Title, []time.Time{slotB}))
	save(t, s, p, "t1", "Alex", "alpha", p.Slots[0].ID, p.Slots[1].ID, p.Slots[1].ID, other.Slots[0].ID)
	want := map[int64]bool{p.Slots[1].ID: true}
	if diff := cmp.Diff(want, load(t, s, p.ID).Answers[0].Yes); diff != "" {
		t.Errorf("Yes slots (-want +got):\n%s", diff)
	}
}

func TestSaveAnswerRefuses(t *testing.T) {
	s, ctx := openStore(t), t.Context()
	p, other := create(t, s, newPoll()), create(t, s, newPoll())
	must(t, s.UpdateValset(ctx, p.ID, version(t, s, p.ID), "", "", []poll.Validator{{Address: "g1a", Moniker: "alpha", Power: 60}}))
	wantErr(t, "inactive validator", s.SaveAnswer(ctx, p.ID, "t", AnswerInput{Name: "x", ValidatorID: validator(t, p, "beta").ID}), ErrNotInValset)
	wantErr(t, "validator of another poll", s.SaveAnswer(ctx, p.ID, "t", AnswerInput{Name: "x", ValidatorID: validator(t, other, "alpha").ID}), ErrNotInValset)

	save(t, s, p, "t", "Alex", "alpha")
	must(t, s.SetClosed(ctx, p.ID, true))
	wantErr(t, "save on a closed poll", s.SaveAnswer(ctx, p.ID, "t", AnswerInput{Name: "x", ValidatorID: validator(t, p, "alpha").ID}), ErrClosed)
	wantErr(t, "delete on a closed poll", s.DeleteAnswerByToken(ctx, p.ID, "t"), ErrClosed)
	must(t, s.DeleteAnswer(ctx, p.ID, load(t, s, p.ID).Answers[0].ID))
	if got := load(t, s, p.ID).Answers; len(got) != 0 {
		t.Errorf("answers after the admin's deletion = %+v, want none", got)
	}
}

func TestAnswerSurvivesValsetChange(t *testing.T) {
	s, ctx := openStore(t), t.Context()
	p := create(t, s, newPoll())
	save(t, s, p, "t", "Alex", "beta", p.Slots[0].ID)
	must(t, s.UpdateValset(ctx, p.ID, version(t, s, p.ID), "", "", []poll.Validator{{Address: "g1a", Moniker: "alpha", Power: 60}}))
	gone := load(t, s, p.ID)
	if len(gone.Answers) != 1 || gone.CountSlot(p.Slots[0].ID).Yes != 0 {
		t.Errorf("validator removed: %d answers, %d counted; want 1 kept, 0 counted", len(gone.Answers), gone.CountSlot(p.Slots[0].ID).Yes)
	}
	must(t, s.UpdateValset(ctx, p.ID, version(t, s, p.ID), "", "", newPoll().Validators))
	if got := load(t, s, p.ID).CountSlot(p.Slots[0].ID).Yes; got != 40 {
		t.Errorf("validator back: %d counted, want 40", got)
	}
}

func TestRemovingSlotDeletesItsAnswers(t *testing.T) {
	s, ctx := openStore(t), t.Context()
	p := create(t, s, newPoll())
	save(t, s, p, "t", "Alex", "alpha", p.Slots[0].ID, p.Slots[1].ID)
	must(t, s.UpdateDetails(ctx, p.ID, version(t, s, p.ID), p.Title, []time.Time{slotB}))
	must(t, s.UpdateDetails(ctx, p.ID, version(t, s, p.ID), p.Title, []time.Time{slotA, slotB}))
	want := map[int64]bool{p.Slots[1].ID: true}
	if diff := cmp.Diff(want, load(t, s, p.ID).Answers[0].Yes); diff != "" {
		t.Errorf("Yes slots (-want +got):\n%s", diff)
	}
}

func TestAnswerTokens(t *testing.T) {
	s, ctx := openStore(t), t.Context()
	p, other := create(t, s, newPoll()), create(t, s, newPoll())
	save(t, s, p, "old", "Alex", "alpha")
	// The same browser token can hold one answer in each poll.
	save(t, s, other, "old", "Alex", "alpha")
	must(t, s.DeleteAnswerByToken(ctx, other.ID, "old"))
	_, err := s.AnswerByToken(ctx, other.ID, "old")
	wantErr(t, "deleted answer", err, ErrNotFound)

	must(t, s.SetAnswerToken(ctx, p.ID, load(t, s, p.ID).Answers[0].ID, "new"))
	_, err = s.AnswerByToken(ctx, p.ID, "old")
	wantErr(t, "replaced token", err, ErrNotFound)
	if _, err = s.AnswerByToken(ctx, p.ID, "new"); err != nil {
		t.Errorf("new token: %v", err)
	}
}

func TestUpdatesNeedTheCurrentVersion(t *testing.T) {
	s := openStore(t)
	p := create(t, s, newPoll())
	seen := p.Version()
	must(t, s.UpdateDetails(t.Context(), p.ID, seen, p.Title, []time.Time{slotA, slotB, slotC}))
	before := load(t, s, p.ID)
	wantErr(t, "details", s.UpdateDetails(t.Context(), p.ID, seen, "x", []time.Time{slotA}), ErrChanged)
	wantErr(t, "valset", s.UpdateValset(t.Context(), p.ID, seen, "", "", p.Validators[:1]), ErrChanged)
	if diff := cmp.Diff(before, load(t, s, p.ID)); diff != "" {
		t.Errorf("a refused update changed the poll (-before +after):\n%s", diff)
	}
	must(t, s.SaveAnswer(t.Context(), p.ID, "hash", AnswerInput{Name: "Ada", ValidatorID: p.Validators[0].ID}))
	if load(t, s, p.ID).Version() != before.Version() {
		t.Error("an answer changed the version")
	}
}

func TestUpdateValsetCustomRetyped(t *testing.T) {
	s := openStore(t)
	n := newPoll()
	n.Validators = []poll.Validator{{Moniker: "alpha", Power: 60}, {Moniker: "beta", Power: 40}}
	p := create(t, s, n)
	alpha, beta := validator(t, p, "alpha"), validator(t, p, "beta")
	// beta was removed and typed again; alpha was renamed and another alpha added.
	must(t, s.UpdateValset(t.Context(), p.ID, p.Version(), "", "", []poll.Validator{
		{Moniker: "Beta", Power: 41}, {ID: alpha.ID, Moniker: "omega", Power: 60}, {Moniker: "alpha", Power: 1},
	}))
	got := load(t, s, p.ID)
	if v := validator(t, got, "Beta"); v.ID != beta.ID {
		t.Errorf("retyped validator has ID %d, want %d", v.ID, beta.ID)
	}
	if v := validator(t, got, "alpha"); v.ID == alpha.ID || len(got.Validators) != 3 {
		t.Errorf("validators = %+v, want a new alpha beside omega", got.Validators)
	}
}

package poll_test

import (
	"slices"
	"testing"

	"slotpoll/internal/poll"
)

func TestEnough(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		yes, total int64
		want       bool
	}{
		{413, 620, false},
		{414, 620, true},
		{1198, 1798, false},
		{1199, 1798, true},
		{400, 600, false},
		{401, 600, true},
		{0, 0, false},
		{poll.MaxPower * poll.MaxValidators, poll.MaxPower * poll.MaxValidators, true},
	} {
		got := poll.Count{Yes: tc.yes, Total: tc.total}.Enough()
		if got != tc.want {
			t.Errorf("Count{Yes: %d, Total: %d}.Enough() = %v, want %v", tc.yes, tc.total, got, tc.want)
		}
	}
}

func TestThreshold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ total, want int64 }{
		{620, 414},
		{1798, 1199},
		{600, 401},
		{1, 1},
		{3, 3},
	} {
		if got := poll.Threshold(tc.total); got != tc.want {
			t.Errorf("Threshold(%d) = %d, want %d", tc.total, got, tc.want)
		}
	}
}

func validator(id int64, moniker string, power int64, active bool) poll.Validator {
	return poll.Validator{ID: id, Moniker: moniker, Power: power, Active: active}
}

func answer(id, validatorID int64, name string, yes ...int64) poll.Answer {
	a := poll.Answer{ID: id, ValidatorID: validatorID, Name: name, Yes: map[int64]bool{}}
	for _, slotID := range yes {
		a.Yes[slotID] = true
	}
	return a
}

func monikers(vals []poll.Validator) []string {
	var names []string
	for _, v := range vals {
		names = append(names, v.Moniker)
	}
	return names
}

func TestCountSlot(t *testing.T) {
	t.Parallel()
	const slot, other = 7, 8
	p := poll.Poll{
		Validators: []poll.Validator{
			validator(1, "a", 60, true),
			validator(2, "b", 20, true),
			validator(3, "c", 20, false),
			validator(4, "d", 20, true),
		},
		Answers: []poll.Answer{
			answer(1, 1, "first", slot),
			answer(2, 1, "second", other),
			answer(3, 2, "third", other),
			answer(4, 3, "fourth", slot),
		},
	}

	got := p.CountSlot(slot)

	if got.Yes != 60 || got.Total != 100 {
		t.Errorf("CountSlot(%d) = %d/%d, want 60/100", slot, got.Yes, got.Total)
	}
	if names := monikers(got.Voters); !slices.Equal(names, []string{"a"}) {
		t.Errorf("CountSlot(%d).Voters = %v, want [a]", slot, names)
	}
}

func TestCountSlotCountsAValidatorOnce(t *testing.T) {
	t.Parallel()
	const slot, other = 7, 8
	p := poll.Poll{
		Validators: []poll.Validator{
			validator(1, "a", 60, true),
			validator(2, "b", 40, true),
		},
		Answers: []poll.Answer{
			answer(1, 1, "first", other),
			answer(2, 1, "second", slot),
			answer(3, 1, "third", slot),
			answer(4, 1, "fourth", other),
		},
	}

	got := p.CountSlot(slot)

	if got.Yes != 60 || got.Total != 100 {
		t.Errorf("CountSlot(%d) = %d/%d, want 60/100", slot, got.Yes, got.Total)
	}
	if names := monikers(got.Voters); !slices.Equal(names, []string{"a"}) {
		t.Errorf("CountSlot(%d).Voters = %v, want [a]", slot, names)
	}
}

func TestCountSlotOrdersVoters(t *testing.T) {
	t.Parallel()
	p := poll.Poll{
		Validators: []poll.Validator{
			validator(1, "zed", 10, true),
			validator(2, "beta", 10, true),
			validator(3, "Gamma", 10, true),
			validator(4, "omega", 30, true),
		},
		Answers: []poll.Answer{
			answer(1, 1, "n", 1),
			answer(2, 2, "n", 1),
			answer(3, 3, "n", 1),
			answer(4, 4, "n", 1),
		},
	}

	got := monikers(p.CountSlot(1).Voters)

	if want := []string{"omega", "beta", "Gamma", "zed"}; !slices.Equal(got, want) {
		t.Errorf("CountSlot(1).Voters = %v, want %v", got, want)
	}
}

func TestOrderedValidators(t *testing.T) {
	t.Parallel()
	p := poll.Poll{
		Validators: []poll.Validator{
			validator(1, "beta", 1, true),
			validator(2, "Alpha", 1, true),
			validator(3, "gamma", 1, true),
			validator(4, "Delta", 1, true),
			validator(5, "gone", 1, false),
		},
		Answers: []poll.Answer{
			answer(1, 1, "n", 1),
			answer(2, 2, "n"),
			answer(3, 5, "n", 1),
		},
	}

	answered, silent := p.OrderedValidators()

	if got, want := monikers(answered), []string{"Alpha", "beta"}; !slices.Equal(got, want) {
		t.Errorf("OrderedValidators() answered = %v, want %v", got, want)
	}
	if got, want := monikers(silent), []string{"Delta", "gamma"}; !slices.Equal(got, want) {
		t.Errorf("OrderedValidators() silent = %v, want %v", got, want)
	}
}

func TestOrderedValidatorsBreaksMonikerTies(t *testing.T) {
	t.Parallel()
	p := poll.Poll{
		Validators: []poll.Validator{
			{ID: 3, Moniker: "Same", Address: "g1b", Active: true},
			{ID: 2, Moniker: "same", Address: "g1a", Active: true},
			{ID: 5, Moniker: "twin", Active: true},
			{ID: 4, Moniker: "Twin", Active: true},
		},
	}

	_, silent := p.OrderedValidators()

	var got []int64
	for _, v := range silent {
		got = append(got, v.ID)
	}
	if want := []int64{2, 3, 4, 5}; !slices.Equal(got, want) {
		t.Errorf("OrderedValidators() silent IDs = %v, want %v", got, want)
	}
}

func TestAnswersOf(t *testing.T) {
	t.Parallel()
	p := poll.Poll{
		Answers: []poll.Answer{
			answer(1, 1, "carol"),
			answer(2, 2, "dave"),
			answer(3, 1, "Bob"),
			answer(4, 1, "alice"),
		},
	}

	var got []string
	for _, a := range p.AnswersOf(1) {
		got = append(got, a.Name)
	}

	if want := []string{"alice", "Bob", "carol"}; !slices.Equal(got, want) {
		t.Errorf("AnswersOf(1) = %v, want %v", got, want)
	}
}

package poll

import (
	"cmp"
	"slices"
	"strings"
)

// Count is the voting power available for one slot.
type Count struct {
	Yes, Total int64
	Voters     []Validator // highest power first, then moniker
}

// Threshold returns the smallest voting power that is more than 2/3 of total.
func Threshold(total int64) int64 {
	return 2*total/3 + 1
}

// Enough reports whether more than 2/3 of the voting power is available.
func (c Count) Enough() bool {
	return 3*c.Yes > 2*c.Total
}

// CountSlot returns the voting power available for a slot. A validator counts
// once, when at least one of its operators answered Yes.
func (p Poll) CountSlot(slotID int64) Count {
	yes := make(map[int64]bool)
	for _, a := range p.Answers {
		if a.Yes[slotID] {
			yes[a.ValidatorID] = true
		}
	}

	var c Count
	for _, v := range p.Validators {
		if !v.Active {
			continue
		}
		c.Total += v.Power
		if yes[v.ID] {
			c.Yes += v.Power
			c.Voters = append(c.Voters, v)
		}
	}
	slices.SortFunc(c.Voters, func(a, b Validator) int {
		return cmp.Or(cmp.Compare(b.Power, a.Power), compareMonikers(a, b))
	})
	return c
}

// OrderedValidators splits the current valset into validators with at least one
// answer and validators with none, each ordered by moniker.
func (p Poll) OrderedValidators() (answered, silent []Validator) {
	hasAnswer := make(map[int64]bool)
	for _, a := range p.Answers {
		hasAnswer[a.ValidatorID] = true
	}

	for _, v := range p.Validators {
		switch {
		case !v.Active:
		case hasAnswer[v.ID]:
			answered = append(answered, v)
		default:
			silent = append(silent, v)
		}
	}
	slices.SortFunc(answered, compareMonikers)
	slices.SortFunc(silent, compareMonikers)
	return answered, silent
}

// AnswersOf returns a validator's answers ordered by name, ignoring case.
func (p Poll) AnswersOf(validatorID int64) []Answer {
	var answers []Answer
	for _, a := range p.Answers {
		if a.ValidatorID == validatorID {
			answers = append(answers, a)
		}
	}
	slices.SortFunc(answers, func(a, b Answer) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(a.ID, b.ID),
		)
	})
	return answers
}

// compareMonikers orders validators by moniker ignoring case, then by address
// and ID so that equal monikers keep a stable order.
func compareMonikers(a, b Validator) int {
	return cmp.Or(
		strings.Compare(strings.ToLower(a.Moniker), strings.ToLower(b.Moniker)),
		strings.Compare(a.Address, b.Address),
		cmp.Compare(a.ID, b.ID),
	)
}

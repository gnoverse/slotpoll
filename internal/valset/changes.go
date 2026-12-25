package valset

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"slotpoll/internal/poll"
)

// Rename is a validator whose moniker differs between two valsets.
type Rename struct {
	Address, Old, New string
}

// PowerChange is a validator whose voting power differs between two valsets.
type PowerChange struct {
	Validator poll.Validator // holds the new power
	Old       int64
}

// Changes is how a new valset differs from an old one.
type Changes struct {
	Added, Removed     []poll.Validator
	Renamed            []Rename
	Power              []PowerChange
	OldTotal, NewTotal int64
}

// Compare matches the validators of two valsets by address. Inactive validators
// of the old valset are ignored.
func Compare(old, new []poll.Validator) Changes {
	var c Changes
	before := make(map[string]poll.Validator, len(old))
	for _, v := range old {
		if v.Active {
			before[v.Address] = v
			c.OldTotal += v.Power
		}
	}
	kept := make(map[string]bool, len(new))
	for _, v := range new {
		c.NewTotal += v.Power
		was, ok := before[v.Address]
		if !ok {
			c.Added = append(c.Added, v)
			continue
		}
		kept[v.Address] = true
		if was.Moniker != v.Moniker {
			c.Renamed = append(c.Renamed, Rename{Address: v.Address, Old: was.Moniker, New: v.Moniker})
		}
		if was.Power != v.Power {
			c.Power = append(c.Power, PowerChange{Validator: v, Old: was.Power})
		}
	}
	for _, v := range old {
		if v.Active && !kept[v.Address] {
			c.Removed = append(c.Removed, v)
		}
	}
	return c
}

// Empty reports whether no validator was added, removed, renamed or given
// another power.
func (c Changes) Empty() bool {
	return len(c.Added) == 0 && len(c.Removed) == 0 && len(c.Renamed) == 0 && len(c.Power) == 0
}

// Fingerprint identifies the addresses, monikers and powers of a valset,
// whatever their order, as a hex SHA-256.
func Fingerprint(vals []poll.Validator) string {
	sorted := slices.SortedFunc(slices.Values(vals), func(a, b poll.Validator) int {
		return cmp.Or(
			cmp.Compare(a.Address, b.Address),
			cmp.Compare(a.Moniker, b.Moniker),
			cmp.Compare(a.Power, b.Power),
		)
	})
	var b strings.Builder
	for _, v := range sorted {
		// Quoting keeps one field from being read as part of another.
		fmt.Fprintf(&b, "%q %q %d\n", v.Address, v.Moniker, v.Power)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// CheckCustom reports why vals cannot be a custom valset. Its limits on the
// number of validators and on their power keep vote counting from overflowing.
func CheckCustom(vals []poll.Validator) error {
	if len(vals) == 0 {
		return errors.New("the valset has no validator")
	}
	if len(vals) > poll.MaxValidators {
		return fmt.Errorf("the valset has %d validators, more than the %d allowed", len(vals), poll.MaxValidators)
	}
	seen := make(map[string]bool, len(vals))
	for _, v := range vals {
		moniker := strings.TrimSpace(v.Moniker)
		if moniker == "" {
			return errors.New("a validator has no name")
		}
		if utf8.RuneCountInString(moniker) > poll.MaxName {
			return fmt.Errorf("the validator name %q is longer than %d characters", moniker, poll.MaxName)
		}
		if seen[strings.ToLower(moniker)] {
			return fmt.Errorf("two validators are named %q", moniker)
		}
		seen[strings.ToLower(moniker)] = true
		if v.Power < 1 || v.Power > poll.MaxPower {
			return fmt.Errorf("the voting power of %q must be from 1 to %d", moniker, int64(poll.MaxPower))
		}
	}
	return nil
}

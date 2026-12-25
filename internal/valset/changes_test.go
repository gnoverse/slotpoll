package valset

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"slotpoll/internal/poll"
)

func val(address, moniker string, power int64) poll.Validator {
	return poll.Validator{Address: address, Moniker: moniker, Power: power, Active: true}
}

func TestCompare(t *testing.T) {
	gone := val("g1x", "gone long ago", 1000)
	gone.Active = false
	stored := func(id int64, v poll.Validator) poll.Validator { v.ID = id; return v }
	old := []poll.Validator{
		stored(1, val("g1a", "alice", 100)),
		stored(2, val("g1b", "bob", 500)),
		stored(3, val("g1c", "carol", 20)),
		stored(4, gone),
	}
	updated := []poll.Validator{
		val("g1d", "dave", 500),
		val("g1c", "carol", 60),
		val("g1a", "alicia", 100),
	}
	want := Changes{
		Added:    []poll.Validator{val("g1d", "dave", 500)},
		Removed:  []poll.Validator{stored(2, val("g1b", "bob", 500))},
		Renamed:  []Rename{{Address: "g1a", Old: "alice", New: "alicia"}},
		Power:    []PowerChange{{Validator: val("g1c", "carol", 60), Old: 20}},
		OldTotal: 620,
		NewTotal: 660,
	}
	got := Compare(old, updated)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Compare(%v, %v) = %+v, want %+v", old, updated, got, want)
	}
	if got.Empty() {
		t.Errorf("Compare(%v, %v).Empty() = true, want false", old, updated)
	}
}

func TestCompareIdentical(t *testing.T) {
	vals := []poll.Validator{val("g1a", "alice", 10), val("g1b", "bob", 20)}
	got := Compare(vals, slices.Clone(vals))
	if !got.Empty() || got.OldTotal != 30 || got.NewTotal != 30 {
		t.Errorf("Compare(%v, same) = %+v, want no change and totals of 30", vals, got)
	}
}

func TestChangesEmpty(t *testing.T) {
	a := val("g1a", "alice", 10)
	tests := []struct {
		name     string
		old, new []poll.Validator
	}{
		{"added", nil, []poll.Validator{a}},
		{"removed", []poll.Validator{a}, nil},
		{"renamed", []poll.Validator{a}, []poll.Validator{val("g1a", "al", 10)}},
		{"power", []poll.Validator{a}, []poll.Validator{val("g1a", "alice", 11)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if Compare(tc.old, tc.new).Empty() {
				t.Errorf("Compare(%v, %v).Empty() = true, want false", tc.old, tc.new)
			}
		})
	}
}

func TestFingerprint(t *testing.T) {
	vals := []poll.Validator{val("g1a", "alice", 10), val("g1b", "bob", 20), val("g1c", "carol", 30)}
	want := Fingerprint(vals)
	if len(want) != 64 {
		t.Errorf("Fingerprint(%v) = %q, want 64 hex digits", vals, want)
	}

	shuffled := []poll.Validator{vals[2], vals[0], vals[1]}
	before := slices.Clone(shuffled)
	if got := Fingerprint(shuffled); got != want {
		t.Errorf("Fingerprint(%v) = %q, want %q", shuffled, got, want)
	}
	if !slices.Equal(shuffled, before) {
		t.Errorf("Fingerprint reordered its input to %v", shuffled)
	}

	for name, changed := range map[string]poll.Validator{
		"moniker": val("g1a", "alicia", 10),
		"power":   val("g1a", "alice", 11),
		"address": val("g1z", "alice", 10),
	} {
		other := []poll.Validator{changed, vals[1], vals[2]}
		if Fingerprint(other) == want {
			t.Errorf("Fingerprint does not change with the %s", name)
		}
	}
}

// custom returns n valid validators of a custom valset.
func custom(n int) []poll.Validator {
	out := make([]poll.Validator, 0, n)
	for i := range n {
		out = append(out, val("", fmt.Sprintf("val %d", i), 10))
	}
	return out
}

func TestCheckCustom(t *testing.T) {
	tests := []struct {
		name string
		vals []poll.Validator
		ok   bool
	}{
		{"two validators", custom(2), true},
		{"most validators", custom(poll.MaxValidators), true},
		{"lowest power", []poll.Validator{val("", "alice", 1)}, true},
		{"highest power", []poll.Validator{val("", "alice", poll.MaxPower)}, true},
		{"longest moniker", []poll.Validator{val("", strings.Repeat("a", poll.MaxName), 10)}, true},
		{"longest moniker, multi-byte", []poll.Validator{val("", strings.Repeat("é", poll.MaxName), 10)}, true},
		{"longest moniker, padded", []poll.Validator{val("", " "+strings.Repeat("a", poll.MaxName)+" ", 10)}, true},
		{"moniker too long", []poll.Validator{val("", strings.Repeat("a", poll.MaxName+1), 10)}, false},
		{"no validator", nil, false},
		{"blank moniker", []poll.Validator{val("", "  ", 10)}, false},
		{"same moniker", []poll.Validator{val("", "Alice", 10), val("", "alice ", 10)}, false},
		{"power 0", []poll.Validator{val("", "alice", 0)}, false},
		{"power above the limit", []poll.Validator{val("", "alice", poll.MaxPower+1)}, false},
		{"too many validators", custom(poll.MaxValidators + 1), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckCustom(tc.vals); (err == nil) != tc.ok {
				t.Errorf("CheckCustom(%s) = %v, want accepted %t", tc.name, err, tc.ok)
			}
		})
	}
}

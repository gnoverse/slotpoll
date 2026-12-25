// Package poll holds the domain of an upgrade slot poll and counts voting power.
package poll

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// Limits on what a poll holds.
const (
	// MaxValidators is the largest number of validators in a poll.
	MaxValidators = 500
	// MaxPower is the largest voting power of one validator. MaxValidators of
	// them still fit in an int64 once tripled, as Count.Enough requires.
	MaxPower = 1_000_000_000_000
	// MaxSlots is the largest number of time slots in a poll.
	MaxSlots = 200
	// MaxTitle is the longest poll title, in characters.
	MaxTitle = 120
	// MaxName is the longest name, in characters.
	MaxName = 60
	// MaxPassword is the longest password in bytes, which is bcrypt's limit.
	MaxPassword = 72
)

// Network is where a poll's valset comes from.
type Network string

// The valset sources.
const (
	Mainnet Network = "mainnet"
	Onyx    Network = "onyx"
	Custom  Network = "custom"
)

// Validator is one member of a poll's valset, present or past.
type Validator struct {
	ID      int64  // 0 until stored
	Address string // empty for a custom valset
	Moniker string
	Power   int64
	Active  bool // in the current valset
}

// Slot is a proposed start time.
type Slot struct {
	ID int64
	At time.Time
}

// Answer is one operator's availability for a validator.
type Answer struct {
	ID, ValidatorID int64
	Name            string
	Yes             map[int64]bool // by slot ID; absent means No
	UpdatedAt       time.Time
}

// Poll is a set of time slots that validator operators answer.
type Poll struct {
	ID, Title           string
	Network             Network
	PasswordHash        string // empty: no password
	AccessToken         string // what a browser holds once the password was typed
	Closed              bool
	Chain, Height       string // of the last import; empty for a custom valset
	ValsetAt, CreatedAt time.Time
	Validators          []Validator // active or not
	Slots               []Slot      // by time
	Answers             []Answer
}

// Version identifies the title, slots and current valset of the poll. An admin
// page carries the version it shows, so that saving it cannot undo a change
// made since.
func (p Poll) Version() string {
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%q\n", p.Title)
	for _, s := range p.Slots {
		_, _ = fmt.Fprintf(hash, "slot %d %d\n", s.ID, s.At.Unix())
	}
	for _, v := range p.Validators {
		if v.Active {
			_, _ = fmt.Fprintf(hash, "validator %d %q %q %d\n", v.ID, v.Address, v.Moniker, v.Power)
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

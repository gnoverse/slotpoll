package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"slotpoll/internal/poll"
)

// NewPoll is what an admin chooses when creating a poll.
type NewPoll struct {
	Title         string
	Network       poll.Network
	PasswordHash  string
	Chain, Height string
	Validators    []poll.Validator
	Slots         []time.Time
}

// CreatePoll stores a poll and returns its ID, which is hard to guess.
func (s *Store) CreatePoll(ctx context.Context, n NewPoll) (string, error) {
	if err := checkLimits(n.Validators); err != nil {
		return "", err
	}
	id, now := randomID(), time.Now().Unix()
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO polls
			(id, title, network, password_hash, access_token, chain, height, valset_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, n.Title, n.Network, n.PasswordHash, randomID(), n.Chain, n.Height, now, now); err != nil {
			return fmt.Errorf("insert poll: %w", err)
		}
		for _, v := range n.Validators {
			if err := insertValidator(ctx, tx, id, v); err != nil {
				return err
			}
		}
		return insertSlots(ctx, tx, id, n.Slots)
	})
	return id, err
}

const pollColumns = "id, title, network, password_hash, access_token, closed, chain, height, valset_at, created_at"

func scanPoll(rows *sql.Rows) (poll.Poll, error) {
	var p poll.Poll
	var valsetAt, createdAt int64
	err := rows.Scan(&p.ID, &p.Title, &p.Network, &p.PasswordHash, &p.AccessToken, &p.Closed, &p.Chain, &p.Height, &valsetAt, &createdAt)
	p.ValsetAt, p.CreatedAt = instant(valsetAt), instant(createdAt)
	return p, err
}

// Poll returns a poll with its validators, slots and answers.
func (s *Store) Poll(ctx context.Context, id string) (poll.Poll, error) {
	polls, err := s.load(ctx, "SELECT "+pollColumns+" FROM polls WHERE id = ?", id)
	if err != nil {
		return poll.Poll{}, err
	}
	if len(polls) == 0 {
		return poll.Poll{}, ErrNotFound
	}
	return polls[0], nil
}

// Polls returns every poll, newest first.
func (s *Store) Polls(ctx context.Context) ([]poll.Poll, error) {
	return s.load(ctx, "SELECT "+pollColumns+" FROM polls ORDER BY seq DESC")
}

// load reads the polls of a query and everything they hold, in one read
// transaction so that the parts agree with each other.
func (s *Store) load(ctx context.Context, query string, args ...any) (polls []poll.Poll, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, rollback)
		}
	}()
	polls, err = collect(ctx, tx, scanPoll, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read polls: %w", err)
	}
	for i := range polls {
		if err := loadParts(ctx, tx, &polls[i]); err != nil {
			return nil, fmt.Errorf("read poll: %w", err)
		}
	}
	return polls, nil
}

func loadParts(ctx context.Context, tx *sql.Tx, p *poll.Poll) (err error) {
	if p.Validators, err = validatorsOf(ctx, tx, p.ID); err != nil {
		return err
	}
	if p.Slots, err = slotsOf(ctx, tx, p.ID); err != nil {
		return err
	}
	p.Answers, err = answersWhere(ctx, tx, "poll_id = ?", p.ID)
	return err
}

func validatorsOf(ctx context.Context, tx *sql.Tx, pollID string) ([]poll.Validator, error) {
	return collect(ctx, tx, func(rows *sql.Rows) (v poll.Validator, err error) {
		err = rows.Scan(&v.ID, &v.Address, &v.Moniker, &v.Power, &v.Active)
		return v, err
	}, "SELECT id, address, moniker, power, active FROM validators WHERE poll_id = ? ORDER BY id", pollID)
}

func slotsOf(ctx context.Context, tx *sql.Tx, pollID string) ([]poll.Slot, error) {
	return collect(ctx, tx, func(rows *sql.Rows) (slot poll.Slot, err error) {
		var at int64
		err = rows.Scan(&slot.ID, &at)
		slot.At = instant(at)
		return slot, err
	}, "SELECT id, at FROM slots WHERE poll_id = ? ORDER BY at", pollID)
}

// UpdateDetails changes the title and the slots. A slot kept at the same
// instant keeps its answers. It returns ErrChanged unless seen is the poll's
// version.
func (s *Store) UpdateDetails(ctx context.Context, id, seen, title string, slots []time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := checkVersion(ctx, tx, id, seen); err != nil {
			return err
		}
		if err := execOne(ctx, tx, "UPDATE polls SET title = ? WHERE id = ?", title, id); err != nil {
			return err
		}
		current, err := slotsOf(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, slot := range current {
			if slices.ContainsFunc(slots, slot.At.Equal) {
				continue
			}
			if err := execOne(ctx, tx, "DELETE FROM slots WHERE id = ?", slot.ID); err != nil {
				return err
			}
		}
		return insertSlots(ctx, tx, id, slots)
	})
}

// insertSlots adds the slots the poll does not have yet.
func insertSlots(ctx context.Context, tx *sql.Tx, pollID string, slots []time.Time) error {
	for _, at := range slots {
		if _, err := tx.ExecContext(ctx, "INSERT INTO slots (poll_id, at) VALUES (?, ?) ON CONFLICT DO NOTHING", pollID, at.Unix()); err != nil {
			return fmt.Errorf("insert slot: %w", err)
		}
	}
	return nil
}

// SetPassword changes the password hash, empty for none. Browsers let in by
// the previous password have to type the new one.
func (s *Store) SetPassword(ctx context.Context, id, hash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return execOne(ctx, tx, "UPDATE polls SET password_hash = ?, access_token = ? WHERE id = ?", hash, randomID(), id)
	})
}

// SetClosed closes or reopens a poll.
func (s *Store) SetClosed(ctx context.Context, id string, closed bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return execOne(ctx, tx, "UPDATE polls SET closed = ? WHERE id = ?", closed, id)
	})
}

// DeletePoll removes a poll and everything it holds.
func (s *Store) DeletePoll(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return execOne(ctx, tx, "DELETE FROM polls WHERE id = ?", id)
	})
}

// UpdateValset makes vals the poll's valset. Validators that left stay
// inactive, and one that returns gets its answers back. It returns ErrChanged
// unless seen is the poll's version.
func (s *Store) UpdateValset(ctx context.Context, id, seen, chain, height string, vals []poll.Validator) error {
	if err := checkLimits(vals); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := checkVersion(ctx, tx, id, seen); err != nil {
			return err
		}
		if err := execOne(ctx, tx, "UPDATE polls SET chain = ?, height = ?, valset_at = ? WHERE id = ?", chain, height, time.Now().Unix(), id); err != nil {
			return err
		}
		known, err := validatorsOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE validators SET active = 0 WHERE poll_id = ?", id); err != nil {
			return err
		}
		claimed := map[int64]bool{}
		for _, v := range vals {
			claimed[v.ID] = true
		}
		for _, v := range vals {
			storedID, err := matchValidator(known, claimed, v)
			if err != nil {
				return err
			}
			if storedID == 0 {
				err = insertValidator(ctx, tx, id, v)
			} else {
				err = execOne(ctx, tx, "UPDATE validators SET address = ?, moniker = ?, power = ?, active = 1 WHERE id = ?", v.Address, v.Moniker, v.Power, storedID)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// matchValidator returns the ID of the known validator that v updates, or 0
// for a new one. A validator with an address is matched by it. A custom one is
// matched by ID or, when it was removed and typed again, by moniker, unless
// another row claims that ID.
func matchValidator(known []poll.Validator, claimed map[int64]bool, v poll.Validator) (int64, error) {
	i := slices.IndexFunc(known, func(k poll.Validator) bool {
		switch {
		case v.ID != 0:
			return k.ID == v.ID
		case v.Address != "":
			return k.Address == v.Address
		default:
			return !claimed[k.ID] && strings.EqualFold(k.Moniker, v.Moniker)
		}
	})
	if i >= 0 {
		return known[i].ID, nil
	}
	if v.ID != 0 {
		return 0, ErrNotInValset
	}
	return 0, nil
}

func checkVersion(ctx context.Context, tx *sql.Tx, id, seen string) error {
	polls, err := collect(ctx, tx, scanPoll, "SELECT "+pollColumns+" FROM polls WHERE id = ?", id)
	if err != nil {
		return err
	}
	if len(polls) == 0 {
		return ErrNotFound
	}
	if err := loadParts(ctx, tx, &polls[0]); err != nil {
		return err
	}
	if polls[0].Version() != seen {
		return ErrChanged
	}
	return nil
}

func insertValidator(ctx context.Context, tx *sql.Tx, pollID string, v poll.Validator) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO validators (poll_id, address, moniker, power, active) VALUES (?, ?, ?, ?, 1)", pollID, v.Address, v.Moniker, v.Power); err != nil {
		return fmt.Errorf("insert validator: %w", err)
	}
	return nil
}

// checkLimits refuses a valset on which counting could overflow.
func checkLimits(vals []poll.Validator) error {
	if len(vals) == 0 || len(vals) > poll.MaxValidators {
		return fmt.Errorf("a valset holds 1 to %d validators, not %d", poll.MaxValidators, len(vals))
	}
	for _, v := range vals {
		if v.Power < 1 || v.Power > poll.MaxPower {
			return fmt.Errorf("validator %q has voting power %d, outside 1 to %d", v.Moniker, v.Power, int64(poll.MaxPower))
		}
	}
	return nil
}

// randomID returns 128 random bits as lower case text.
func randomID() string { return strings.ToLower(rand.Text()) }

func instant(unix int64) time.Time { return time.Unix(unix, 0).UTC() }

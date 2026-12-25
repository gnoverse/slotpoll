package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"slotpoll/internal/poll"
)

// AnswerInput is what an operator sends. Slots not listed are a No.
type AnswerInput struct {
	Name        string
	ValidatorID int64
	SlotIDs     []int64
}

// SaveAnswer creates the answer held by tokenHash, or updates it if it exists.
// Slots the poll does not have are ignored: they were removed while the
// operator was answering.
func (s *Store) SaveAnswer(ctx context.Context, pollID, tokenHash string, in AnswerInput) error {
	name := strings.TrimSpace(in.Name)
	key := strings.ToLower(name)
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := checkOpen(ctx, tx, pollID); err != nil {
			return err
		}
		if found, err := exists(ctx, tx, "SELECT 1 FROM validators WHERE id = ? AND poll_id = ? AND active = 1", in.ValidatorID, pollID); err != nil {
			return err
		} else if !found {
			return ErrNotInValset
		}
		if found, err := exists(ctx, tx, "SELECT 1 FROM answers WHERE poll_id = ? AND validator_id = ? AND name_key = ? AND token_hash <> ?", pollID, in.ValidatorID, key, tokenHash); err != nil {
			return err
		} else if found {
			return ErrNameTaken
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO answers (poll_id, validator_id, name, name_key, token_hash, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (poll_id, token_hash) DO UPDATE SET
				validator_id = excluded.validator_id, name = excluded.name,
				name_key = excluded.name_key, updated_at = excluded.updated_at
			RETURNING id`, pollID, in.ValidatorID, name, key, tokenHash, time.Now().Unix()).Scan(&id); err != nil {
			return fmt.Errorf("save answer: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM answer_slots WHERE answer_id = ?", id); err != nil {
			return err
		}
		for _, slotID := range in.SlotIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO answer_slots (answer_id, slot_id)
				SELECT ?, id FROM slots WHERE id = ? AND poll_id = ? ON CONFLICT DO NOTHING`, id, slotID, pollID); err != nil {
				return fmt.Errorf("save slot: %w", err)
			}
		}
		return nil
	})
}

// AnswerByToken returns the answer held by tokenHash.
func (s *Store) AnswerByToken(ctx context.Context, pollID, tokenHash string) (poll.Answer, error) {
	answers, err := answersWhere(ctx, s.db, "poll_id = ? AND token_hash = ?", pollID, tokenHash)
	if err != nil {
		return poll.Answer{}, err
	}
	if len(answers) == 0 {
		return poll.Answer{}, ErrNotFound
	}
	return answers[0], nil
}

// DeleteAnswerByToken deletes an operator's own answer, unless the poll is closed.
func (s *Store) DeleteAnswerByToken(ctx context.Context, pollID, tokenHash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := checkOpen(ctx, tx, pollID); err != nil {
			return err
		}
		return execOne(ctx, tx, "DELETE FROM answers WHERE poll_id = ? AND token_hash = ?", pollID, tokenHash)
	})
}

// DeleteAnswer deletes an answer on behalf of an admin, even on a closed poll.
func (s *Store) DeleteAnswer(ctx context.Context, pollID string, answerID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return execOne(ctx, tx, "DELETE FROM answers WHERE poll_id = ? AND id = ?", pollID, answerID)
	})
}

// SetAnswerToken replaces the token that can edit an answer.
func (s *Store) SetAnswerToken(ctx context.Context, pollID string, answerID int64, tokenHash string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return execOne(ctx, tx, "UPDATE answers SET token_hash = ? WHERE poll_id = ? AND id = ?", tokenHash, pollID, answerID)
	})
}

// answersWhere reads the answers matching a condition on the answers table,
// oldest first.
func answersWhere(ctx context.Context, q querier, condition string, args ...any) ([]poll.Answer, error) {
	answers, err := collect(ctx, q, func(rows *sql.Rows) (poll.Answer, error) {
		a := poll.Answer{Yes: map[int64]bool{}}
		var updatedAt int64
		err := rows.Scan(&a.ID, &a.ValidatorID, &a.Name, &updatedAt)
		a.UpdatedAt = instant(updatedAt)
		return a, err
	}, "SELECT id, validator_id, name, updated_at FROM answers WHERE "+condition+" ORDER BY id", args...)
	if err != nil {
		return nil, fmt.Errorf("read answers: %w", err)
	}
	byID := make(map[int64]poll.Answer, len(answers))
	for _, a := range answers {
		byID[a.ID] = a
	}
	type yes struct{ answerID, slotID int64 }
	all, err := collect(ctx, q, func(rows *sql.Rows) (y yes, err error) {
		err = rows.Scan(&y.answerID, &y.slotID)
		return y, err
	}, "SELECT answer_id, slot_id FROM answer_slots WHERE answer_id IN (SELECT id FROM answers WHERE "+condition+")", args...)
	if err != nil {
		return nil, fmt.Errorf("read answered slots: %w", err)
	}
	for _, y := range all {
		if a, ok := byID[y.answerID]; ok {
			a.Yes[y.slotID] = true
		}
	}
	return answers, nil
}

func checkOpen(ctx context.Context, tx *sql.Tx, pollID string) error {
	var closed bool
	err := tx.QueryRowContext(ctx, "SELECT closed FROM polls WHERE id = ?", pollID).Scan(&closed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case closed:
		return ErrClosed
	}
	return nil
}

func exists(ctx context.Context, tx *sql.Tx, query string, args ...any) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, query, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

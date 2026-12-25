// Package valset reads a network's valset from gnockpit and compares valsets.
package valset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"slotpoll/internal/poll"
)

// maxResponse is the most bytes read from a gnockpit response.
const maxResponse = 8 << 20

// Snapshot is the valset of a network at one height.
type Snapshot struct {
	Chain, Height string
	Validators    []poll.Validator // all active
}

// status is the part of a gnockpit status response that describes the valset.
type status struct {
	Chain   string `json:"chain"`
	Height  string `json:"height"`
	Network struct {
		CatchingUp bool `json:"catching_up"`
	} `json:"network"`
	Validators []struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Power   string `json:"voting_power"`
	} `json:"validators"`
}

// Fetch reads the valset from the gnockpit status address url. The client sets
// the timeout. A halted chain still has a valset and is accepted.
func Fetch(ctx context.Context, client *http.Client, url string) (Snapshot, error) {
	body, err := get(ctx, client, url)
	if err != nil {
		return Snapshot{}, err
	}
	var s status
	if err := json.Unmarshal(body, &s); err != nil {
		return Snapshot{}, fmt.Errorf("gnockpit's answer is not a gnockpit status: %w", err)
	}
	return s.snapshot()
}

func get(ctx context.Context, client *http.Client, url string) (body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("gnockpit's address is invalid: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach gnockpit: %w", err)
	}
	defer func() {
		err = errors.Join(err, resp.Body.Close())
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gnockpit answered with HTTP status %s", resp.Status)
	}
	// One byte past the limit tells a response that is too large from one that fits.
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("gnockpit's answer was cut short: %w", err)
	}
	if len(body) > maxResponse {
		return nil, fmt.Errorf("gnockpit's answer is too large: more than %d bytes", maxResponse)
	}
	return body, nil
}

// snapshot checks the response and converts it. Its limits on the number of
// validators and on their power keep vote counting from overflowing.
func (s status) snapshot() (Snapshot, error) {
	if s.Network.CatchingUp {
		return Snapshot{}, errors.New("gnockpit's node is still catching up, so its valset may be old")
	}
	if len(s.Validators) == 0 {
		return Snapshot{}, errors.New("gnockpit lists no validator")
	}
	if len(s.Validators) > poll.MaxValidators {
		return Snapshot{}, fmt.Errorf("gnockpit lists %d validators, more than the %d allowed", len(s.Validators), poll.MaxValidators)
	}
	vals := make([]poll.Validator, 0, len(s.Validators))
	seen := make(map[string]bool, len(s.Validators))
	for _, v := range s.Validators {
		if v.Address == "" {
			return Snapshot{}, fmt.Errorf("gnockpit lists validator %q with no address", v.Name)
		}
		if seen[v.Address] {
			return Snapshot{}, fmt.Errorf("gnockpit lists validator %s twice", v.Address)
		}
		seen[v.Address] = true
		power, err := strconv.ParseInt(v.Power, 10, 64)
		if err != nil || power < 1 || power > poll.MaxPower {
			return Snapshot{}, fmt.Errorf("gnockpit gives validator %s the voting power %q, not a whole number from 1 to %d",
				v.Address, v.Power, int64(poll.MaxPower))
		}
		moniker := v.Name
		if strings.TrimSpace(moniker) == "" {
			moniker = v.Address
		}
		vals = append(vals, poll.Validator{Address: v.Address, Moniker: moniker, Power: power, Active: true})
	}
	return Snapshot{Chain: s.Chain, Height: s.Height, Validators: vals}, nil
}

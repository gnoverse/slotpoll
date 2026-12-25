package valset

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"slotpoll/internal/poll"
)

// serve answers every request with status and body.
func serve(t *testing.T, status int, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		// A client that stops reading early makes the write fail, which is expected.
		if _, err := w.Write(body); err != nil {
			t.Logf("write response: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fetch(t *testing.T, body []byte) (Snapshot, error) {
	t.Helper()
	srv := serve(t, http.StatusOK, body)
	return Fetch(context.Background(), srv.Client(), srv.URL)
}

// entry is one validator of a response; a nil field is left out.
type entry map[string]any

func validator(address, power string) entry {
	return entry{"name": "val " + address, "address": address, "voting_power": power}
}

func validators(n int) []entry {
	out := make([]entry, 0, n)
	for i := range n {
		out = append(out, validator(fmt.Sprintf("g1%d", i), "10"))
	}
	return out
}

func response(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("json.Marshal(%v): %v", fields, err)
	}
	return body
}

func withValidators(t *testing.T, vals ...entry) []byte {
	t.Helper()
	return response(t, map[string]any{"chain": "test-1", "height": "7", "validators": vals})
}

func TestFetchRecorded(t *testing.T) {
	tests := []struct {
		file, chain, height string
		count               int
		total               int64
		powers              map[string]int64 // by moniker
	}{
		{"testdata/mainnet.json", "gnoland-1", "2533219", 17, 620, nil},
		{"testdata/onyx.json", "onyx-1", "2120553", 45, 1798, map[string]int64{"gno-core-validator-1": 1199}},
	}
	for _, tc := range tests {
		t.Run(tc.chain, func(t *testing.T) {
			body, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			got, err := fetch(t, body)
			if err != nil {
				t.Fatalf("Fetch(%s): %v", tc.file, err)
			}
			if got.Chain != tc.chain || got.Height != tc.height {
				t.Errorf("Fetch(%s) chain, height = %q, %q, want %q, %q", tc.file, got.Chain, got.Height, tc.chain, tc.height)
			}
			if len(got.Validators) != tc.count {
				t.Errorf("Fetch(%s) has %d validators, want %d", tc.file, len(got.Validators), tc.count)
			}
			var total int64
			powers := map[string]int64{}
			for _, v := range got.Validators {
				total += v.Power
				powers[v.Moniker] = v.Power
				if !v.Active || v.Address == "" || v.ID != 0 {
					t.Errorf("Fetch(%s) validator = %+v, want active, with an address and no ID", tc.file, v)
				}
			}
			if total != tc.total {
				t.Errorf("Fetch(%s) total power = %d, want %d", tc.file, total, tc.total)
			}
			for moniker, want := range tc.powers {
				if powers[moniker] != want {
					t.Errorf("Fetch(%s) power of %s = %d, want %d", tc.file, moniker, powers[moniker], want)
				}
			}
		})
	}
}

func TestFetchRefuses(t *testing.T) {
	good := withValidators(t, validator("g1a", "10"))
	tests := []struct {
		name   string
		status int
		body   []byte
		want   string // part of the error
	}{
		{"HTTP 500", http.StatusInternalServerError, good, "500"},
		{"not JSON", http.StatusOK, []byte("<html>"), "not a gnockpit status"},
		{"no validators field", http.StatusOK, response(t, map[string]any{"chain": "test-1"}), "no validator"},
		{"empty validators", http.StatusOK, withValidators(t, []entry{}...), "no validator"},
		{"empty address", http.StatusOK, withValidators(t, validator("", "10")), "no address"},
		{"duplicate address", http.StatusOK, withValidators(t, validator("g1a", "10"), validator("g1a", "20")), "twice"},
		{"no power", http.StatusOK, withValidators(t, entry{"address": "g1a"}), "voting power"},
		{"power 0", http.StatusOK, withValidators(t, validator("g1a", "0")), "voting power"},
		{"negative power", http.StatusOK, withValidators(t, validator("g1a", "-5")), "voting power"},
		{"fractional power", http.StatusOK, withValidators(t, validator("g1a", "1.5")), "voting power"},
		{"power above the limit", http.StatusOK, withValidators(t, validator("g1a", "1000000000001")), "voting power"},
		{"too many validators", http.StatusOK, withValidators(t, validators(poll.MaxValidators+1)...), "501 validators"},
		{
			"catching up", http.StatusOK,
			response(t, map[string]any{"network": map[string]any{"catching_up": true}, "validators": validators(1)}),
			"gnockpit's node is still catching up, so its valset may be old",
		},
		{"response too large", http.StatusOK, append(good, strings.Repeat(" ", maxResponse)...), "too large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := serve(t, tc.status, tc.body)
			got, err := Fetch(context.Background(), srv.Client(), srv.URL)
			assertRefused(t, got, err, tc.want)
		})
	}

	t.Run("no answer", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(release) }) // runs before srv.Close, which waits for the handler
		client := srv.Client()
		client.Timeout = 50 * time.Millisecond
		got, err := Fetch(context.Background(), client, srv.URL)
		assertRefused(t, got, err, "could not reach gnockpit")
	})
}

func assertRefused(t *testing.T, got Snapshot, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Fetch error = %v, want one containing %q", err, want)
	}
	if !reflect.DeepEqual(got, Snapshot{}) {
		t.Errorf("Fetch = %+v, want a zero Snapshot", got)
	}
}

func TestFetchAcceptsLimits(t *testing.T) {
	tests := []struct {
		name string
		body []byte
	}{
		{"most validators", withValidators(t, validators(poll.MaxValidators)...)},
		{"lowest power", withValidators(t, validator("g1a", "1"))},
		{"highest power", withValidators(t, validator("g1a", "1000000000000"))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := fetch(t, tc.body); err != nil {
				t.Errorf("Fetch: %v, want no error", err)
			}
		})
	}
}

func TestFetchAcceptsHaltedChain(t *testing.T) {
	body := response(t, map[string]any{"status": "down", "reason": "chain stuck", "validators": validators(2)})
	got, err := fetch(t, body)
	if err != nil || len(got.Validators) != 2 {
		t.Errorf("Fetch(%s) = %+v, %v, want 2 validators and no error", body, got, err)
	}
}

func TestFetchNamesUnnamedByAddress(t *testing.T) {
	body := withValidators(t, entry{"address": "g1a", "voting_power": "10"})
	got, err := fetch(t, body)
	if err != nil {
		t.Fatalf("Fetch(%s): %v", body, err)
	}
	if got.Validators[0].Moniker != "g1a" {
		t.Errorf("Fetch(%s) moniker = %q, want %q", body, got.Validators[0].Moniker, "g1a")
	}
}

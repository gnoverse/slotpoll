//go:build live

package valset

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestFetchLive(t *testing.T) {
	client := &http.Client{Timeout: 10 * time.Second}
	for _, url := range []string{
		"https://gnockpit.gno.land/api/status",
		"https://gnockpit.onyx.testnets.gno.land/api/status",
	} {
		t.Run(url, func(t *testing.T) {
			got, err := Fetch(context.Background(), client, url)
			if err != nil {
				t.Fatalf("Fetch(%s): %v", url, err)
			}
			t.Logf("%s at height %s: %d validators", got.Chain, got.Height, len(got.Validators))
		})
	}
}

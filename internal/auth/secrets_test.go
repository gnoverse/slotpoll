package auth

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestToken(t *testing.T) {
	a, b := NewToken(), NewToken()
	if len(a) != 26 || a == b {
		t.Errorf("tokens %q and %q: want 26 characters, and different", a, b)
	}
	for token, want := range map[string]bool{a: true, "": false, a[:25]: false, a + "A": false, strings.Repeat("a", 26): false, strings.Repeat("!", 26): false} {
		if got := ValidToken(token); got != want {
			t.Errorf("ValidToken(%q) = %v, want %v", token, got, want)
		}
	}
	if HashToken(a) == HashToken(b) || strings.Contains(HashToken(a), a) {
		t.Error("HashToken does not identify a token without revealing it")
	}
}

func TestPassword(t *testing.T) {
	longest := strings.Repeat("x", 72)
	hash, err := HashPassword(longest)
	if err != nil {
		t.Fatalf("72 bytes: %v", err)
	}
	if !CheckPassword(hash, longest) || CheckPassword(hash, longest[:71]) || CheckPassword("", "") {
		t.Error("CheckPassword accepts the wrong password or refuses the right one")
	}
	if _, err := HashPassword(longest + "x"); err == nil {
		t.Error("73 bytes accepted")
	}
}

func TestLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(10, 10*time.Minute)
		for i := range 10 {
			if !l.Try("a") {
				t.Fatalf("try %d refused, want 10 allowed", i+1)
			}
			time.Sleep(time.Second)
		}
		if l.Try("a") || !l.Try("b") {
			t.Error("want the 11th try of a refused and b allowed")
		}
		// The 10th try, one second ago, started ten minutes of refusal.
		time.Sleep(9*time.Minute + 58*time.Second)
		if l.Try("a") {
			t.Error("allowed again before 10 minutes")
		}
		time.Sleep(2 * time.Second)
		if !l.Try("a") {
			t.Error("still refused after 10 minutes")
		}
		if len(l.tries) != 1 {
			t.Errorf("%d addresses remembered, want only a", len(l.tries))
		}
	})
}

func TestLimiterReset(t *testing.T) {
	l := NewLimiter(1, time.Hour)
	l.Try("a")
	l.Reset("a")
	if !l.Try("a") {
		t.Error("refused after a reset")
	}
}

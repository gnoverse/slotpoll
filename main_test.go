package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRunRefusesUnsafeSettings(t *testing.T) {
	alb := []string{"--alb-region=eu-west-1", "--alb-arn=arn:x", "--alb-client-id=c", "--alb-issuer=https://i"}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no admin sign-in":      {nil, "--local-admin"},
		"both sign-ins":         {append([]string{"--local-admin=me@localhost"}, alb...), "not both"},
		"partial load balancer": {alb[:3], "--alb-issuer"},
		"local admin in public": {[]string{"--local-admin=me@localhost", "--listen=0.0.0.0:0"}, "loopback"},
		"local admin by name":   {[]string{"--local-admin=me@localhost", "--listen=example.org:0"}, "loopback"},
		"no public address":     {append([]string{"--base-url="}, alb...), "--base-url"},
		"extra argument":        {append([]string{"serve"}, alb...), "serve"},
	} {
		t.Run(name, func(t *testing.T) {
			db := filepath.Join(t.TempDir(), "test.db")
			args := append([]string{"--listen=127.0.0.1:0", "--db=" + db, "--base-url=https://slots.example.org"}, tc.args...)
			err := run(t.Context(), args, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("run(%v) = %v, want an error with %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestRunServesUntilStopped(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	logs, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := run(ctx, []string{
			"--local-admin=me@localhost", "--listen=127.0.0.1:0", "--base-url=http://127.0.0.1",
			"--db=" + filepath.Join(t.TempDir(), "test.db"),
		}, output)
		_ = output.Close()
		done <- err
	}()

	lines := bufio.NewScanner(logs)
	if !lines.Scan() {
		t.Fatalf("nothing logged: %v", <-done)
	}
	address := regexp.MustCompile(`127\.0\.0\.1:\d+`).FindString(lines.Text())
	go func() { _, _ = io.Copy(io.Discard, logs) }()
	resp, err := http.Get("http://" + address + "/healthz")
	if err != nil {
		t.Fatalf("first log line %q: %v", lines.Text(), err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	stop()
	if err := <-done; err != nil {
		t.Errorf("run = %v after being stopped, want nil", err)
	}
}

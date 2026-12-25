// Command slotpoll lets validator operators choose time slots for a chain
// upgrade and shows which slots gather enough voting power.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // The container image has no timezone database.

	"slotpoll/internal/auth"
	"slotpoll/internal/poll"
	"slotpoll/internal/store"
	"slotpoll/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "slotpoll:", err)
		os.Exit(1)
	}
}

// settings are the program's flags.
type settings struct {
	listen, db, baseURL    string
	mainnetURL, onyxURL    string
	localAdmin             string
	albRegion, albARN      string
	albClientID, albIssuer string
}

func parseFlags(args []string) (settings, error) {
	var s settings
	flags := flag.NewFlagSet("slotpoll", flag.ContinueOnError)
	flags.StringVar(&s.listen, "listen", "127.0.0.1:8080", "address to listen on")
	flags.StringVar(&s.db, "db", "slotpoll.db", "database file")
	flags.StringVar(&s.baseURL, "base-url", "", "public address of the site, like https://slots.example.org")
	flags.StringVar(&s.mainnetURL, "mainnet-url", "https://gnockpit.gno.land/api/status", "gnockpit status address of Mainnet")
	flags.StringVar(&s.onyxURL, "onyx-url", "https://gnockpit.onyx.testnets.gno.land/api/status", "gnockpit status address of Onyx")
	flags.StringVar(&s.localAdmin, "local-admin", "", "email of an admin signed in without any check, for local use only")
	flags.StringVar(&s.albRegion, "alb-region", "", "AWS region of the load balancer that signs admins in")
	flags.StringVar(&s.albARN, "alb-arn", "", "ARN of that load balancer")
	flags.StringVar(&s.albClientID, "alb-client-id", "", "Cognito client ID it signs admins in with")
	flags.StringVar(&s.albIssuer, "alb-issuer", "", "address of the Cognito user pool")
	if err := flags.Parse(args); err != nil {
		return settings{}, err
	}
	if flags.NArg() > 0 {
		return settings{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	s.baseURL = strings.TrimRight(s.baseURL, "/")
	if u, err := url.Parse(s.baseURL); err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return settings{}, errors.New("--base-url must be a full address, like https://slots.example.org")
	}
	return s, nil
}

// admins returns how admins sign in.
func (s settings) admins(client *http.Client) (web.AdminAuth, error) {
	alb := []struct{ flag, value string }{
		{"--alb-region", s.albRegion}, {"--alb-arn", s.albARN}, {"--alb-client-id", s.albClientID}, {"--alb-issuer", s.albIssuer},
	}
	var missing []string
	for _, f := range alb {
		if f.value == "" {
			missing = append(missing, f.flag)
		}
	}
	switch {
	case s.localAdmin != "" && len(missing) < len(alb):
		return nil, errors.New("use --local-admin or the --alb-* flags, not both")
	case s.localAdmin != "":
		host, _, err := net.SplitHostPort(s.listen)
		if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
			return nil, errors.New("--local-admin lets anyone in: --listen must be a loopback address, like 127.0.0.1:8080")
		}
		return auth.LocalAdmin(s.localAdmin), nil
	case len(missing) == len(alb):
		return nil, errors.New("admins need a way to sign in: use the --alb-* flags, or --local-admin on your own machine")
	case len(missing) > 0:
		return nil, fmt.Errorf("missing %s", strings.Join(missing, ", "))
	}
	return auth.NewALB(auth.ALBConfig{
		KeyURL: "https://public-keys.auth.elb." + s.albRegion + ".amazonaws.com",
		ARN:    s.albARN, ClientID: s.albClientID, Issuer: s.albIssuer,
	}, client), nil
}

// run serves the site until ctx is done.
func run(ctx context.Context, args []string, output io.Writer) (err error) {
	s, err := parseFlags(args)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	admins, err := s.admins(client)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, s.db)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	log := slog.New(slog.NewJSONHandler(output, nil))
	server := &http.Server{
		Handler: web.New(web.Config{
			Store: db, Admins: admins, HTTPClient: client, BaseURL: s.baseURL, Local: s.localAdmin != "", Log: log,
			Networks: map[poll.Network]string{poll.Mainnet: s.mainnetURL, poll.Onyx: s.onyxURL},
		}),
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute, // longer than the load balancer's, which must close first
	}
	listener, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	log.Info("listening", "address", listener.Addr().String(), "base_url", s.baseURL)

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	log.Info("stopping")
	deadline, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return server.Shutdown(deadline)
}

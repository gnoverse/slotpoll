// Package auth identifies admins and protects polls and answers.
package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LocalAdmin is an admin signed in by running the program locally.
type LocalAdmin string

// Email returns the local admin's address.
func (l LocalAdmin) Email(*http.Request) (string, error) { return string(l), nil }

// ALBConfig names the load balancer to trust and the sign-in it performs.
type ALBConfig struct {
	KeyURL   string // https://public-keys.auth.elb.<region>.amazonaws.com
	ARN      string
	ClientID string
	Issuer   string
}

// ALB identifies admins from the token an AWS Application Load Balancer adds
// to the requests it signed in. The format is described in the AWS guide
// "Authenticate users using an Application Load Balancer".
type ALB struct {
	cfg    ALBConfig
	client *http.Client

	mu   sync.Mutex
	keys map[string]*ecdsa.PublicKey // by key ID; a key never changes
}

// NewALB returns an ALB fetching public keys with client.
func NewALB(cfg ALBConfig, client *http.Client) *ALB {
	return &ALB{cfg: cfg, client: client, keys: map[string]*ecdsa.PublicKey{}}
}

type tokenHeader struct {
	Algorithm string     `json:"alg"`
	KeyID     string     `json:"kid"`
	Signer    string     `json:"signer"`
	Issuer    string     `json:"iss"`
	Client    string     `json:"client"`
	Expires   unixSecond `json:"exp"`
}

// unixSecond is a time sent as a JSON number or as a string of digits.
type unixSecond int64

func (u *unixSecond) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 64)
	*u = unixSecond(n)
	return err
}

// Email returns the address of the person the load balancer signed in.
func (a *ALB) Email(r *http.Request) (string, error) {
	parts := strings.Split(r.Header.Get("X-Amzn-Oidc-Data"), ".")
	if len(parts) != 3 {
		return "", errors.New("no load balancer token")
	}
	var header tokenHeader
	if err := decodeJSON(parts[0], &header); err != nil {
		return "", fmt.Errorf("token header: %w", err)
	}
	switch {
	case header.Algorithm != "ES256":
		return "", errors.New("token is not signed with ES256")
	case header.Signer != a.cfg.ARN:
		return "", errors.New("token comes from another load balancer")
	case header.Client != a.cfg.ClientID:
		return "", errors.New("token was issued to another client")
	case header.Issuer != a.cfg.Issuer:
		return "", errors.New("token comes from another issuer")
	case !time.Now().Before(time.Unix(int64(header.Expires), 0)):
		return "", errors.New("token has expired")
	}
	key, err := a.publicKey(r.Context(), header.KeyID)
	if err != nil {
		return "", fmt.Errorf("token key: %w", err)
	}
	signature, err := decode(parts[2])
	if err != nil || len(signature) != 64 {
		return "", errors.New("token signature is malformed")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		return "", errors.New("token signature is wrong")
	}
	var claims struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(parts[1], &claims); err != nil {
		return "", fmt.Errorf("token claims: %w", err)
	}
	if claims.Email == "" {
		return "", errors.New("token has no email")
	}
	return claims.Email, nil
}

// keyIDPattern keeps a key ID from changing the URL it is put in: it comes
// from a header that is not verified yet.
var keyIDPattern = regexp.MustCompile(`^[0-9a-zA-Z-]{1,64}$`)

func (a *ALB) publicKey(ctx context.Context, id string) (key *ecdsa.PublicKey, err error) {
	if !keyIDPattern.MatchString(id) {
		return nil, errors.New("malformed key ID")
	}
	a.mu.Lock()
	known := a.keys[id]
	a.mu.Unlock()
	if known != nil {
		return known, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.KeyURL+"/"+id, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("key server answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(body)
	if block == nil {
		return nil, errors.New("key server sent no PEM key")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("key is not on the P-256 curve")
	}
	a.mu.Lock()
	a.keys[id] = key
	a.mu.Unlock()
	return key, nil
}

func decodeJSON(part string, v any) error {
	b, err := decode(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// decode reads base64url with or without padding: the load balancer pads its
// tokens, unlike the JWT standard.
func decode(part string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(part, "="))
}

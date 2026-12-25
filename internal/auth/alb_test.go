package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testARN    = "arn:aws:elasticloadbalancing:eu-west-1:123456789012:loadbalancer/app/tools/50dc6c495c0c9188"
	testClient = "client-1"
	testIssuer = "https://cognito-idp.eu-west-1.amazonaws.com/eu-west-1_test"
	testKeyID  = "12345678-1234-1234-1234-123456789012"
)

// signer stands in for the load balancer: it signs tokens and serves its key.
type signer struct {
	key      *ecdsa.PrivateKey
	requests atomic.Int64
	alb      *ALB
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func newSigner(t *testing.T) *signer {
	t.Helper()
	s := &signer{key: newKey(t)}
	der, err := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if r.URL.Path != "/"+testKeyID {
			http.NotFound(w, r)
			return
		}
		if err := pem.Encode(w, &pem.Block{Type: "PUBLIC KEY", Bytes: der}); err != nil {
			t.Errorf("serve key: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	s.alb = NewALB(ALBConfig{KeyURL: server.URL, ARN: testARN, ClientID: testClient, Issuer: testIssuer}, server.Client())
	return s
}

// header returns a valid token header with some fields changed; a nil value
// removes the field.
func header(changes map[string]any) map[string]any {
	h := map[string]any{
		"alg": "ES256", "kid": testKeyID, "signer": testARN, "iss": testIssuer, "client": testClient,
		"exp": time.Now().Add(time.Minute).Unix(),
	}
	maps.Copy(h, changes)
	maps.DeleteFunc(h, func(_ string, v any) bool { return v == nil })
	return h
}

func segment(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return base64.URLEncoding.EncodeToString(b) // with padding, as the load balancer does
}

func sign(t *testing.T, key *ecdsa.PrivateKey, header, claims map[string]any) string {
	t.Helper()
	signed := segment(t, header) + "." + segment(t, claims)
	digest := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return signed + "." + base64.URLEncoding.EncodeToString(signature)
}

func requestWith(token string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/admin", nil)
	if token != "" {
		r.Header.Set("X-Amzn-Oidc-Data", token)
	}
	return r
}

var ada = map[string]any{"sub": "1", "email": "ada@example.com"}

func TestALBEmail(t *testing.T) {
	s := newSigner(t)
	inAMinute := strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)
	for _, h := range []map[string]any{header(nil), header(map[string]any{"exp": inAMinute})} {
		email, err := s.alb.Email(requestWith(sign(t, s.key, h, ada)))
		if err != nil || email != "ada@example.com" {
			t.Errorf("Email = %q, %v; want ada@example.com", email, err)
		}
	}
	if n := s.requests.Load(); n != 1 {
		t.Errorf("the key was fetched %d times, want once", n)
	}
}

func TestALBRefuses(t *testing.T) {
	for name, changes := range map[string]map[string]any{
		"alg none":            {"alg": "none"},
		"alg HS256":           {"alg": "HS256"},
		"other load balancer": {"signer": testARN + "x"},
		"other client":        {"client": "x"},
		"other issuer":        {"iss": "x"},
		"expired":             {"exp": time.Now().Add(-time.Second).Unix()},
		"no expiry":           {"exp": nil},
		"unknown key":         {"kid": "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSigner(t)
			refuse(t, s, sign(t, s.key, header(changes), ada))
		})
	}
	s := newSigner(t)
	valid := strings.Split(sign(t, s.key, header(nil), ada), ".")
	for name, token := range map[string]string{
		"no header":       "",
		"two parts":       valid[0] + "." + valid[1],
		"not base64":      "?.?.?",
		"changed payload": valid[0] + "." + segment(t, map[string]any{"email": "eve@example.com"}) + "." + valid[2],
		"another key":     sign(t, newKey(t), header(nil), ada),
		"no email":        sign(t, s.key, header(nil), map[string]any{"sub": "1"}),
	} {
		t.Run(name, func(t *testing.T) { refuse(t, s, token) })
	}
}

func refuse(t *testing.T, s *signer, token string) {
	t.Helper()
	if email, err := s.alb.Email(requestWith(token)); err == nil || email != "" {
		t.Errorf("Email = %q, %v; want an error", email, err)
	}
}

func TestALBKeyIDCannotLeaveTheKeyURL(t *testing.T) {
	s := newSigner(t)
	refuse(t, s, sign(t, s.key, header(map[string]any{"kid": "../x"}), ada))
	if n := s.requests.Load(); n != 0 {
		t.Errorf("%d requests sent for it, want none", n)
	}
}

// A slow key server must not hold up admins whose key is known.
func TestALBKnownKeyDoesNotWait(t *testing.T) {
	s := newSigner(t)
	known := sign(t, s.key, header(nil), ada)
	if _, err := s.alb.Email(requestWith(known)); err != nil {
		t.Fatal(err)
	}
	asked, release := make(chan struct{}), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(asked)
		<-release
		w.WriteHeader(http.StatusNotFound)
	}))
	defer slow.Close()
	s.alb.cfg.KeyURL = slow.URL
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.alb.Email(requestWith(sign(t, s.key, header(map[string]any{"kid": "new"}), ada)))
	}()
	<-asked
	answered := make(chan error, 1)
	go func() {
		_, err := s.alb.Email(requestWith(known))
		answered <- err
	}()
	select {
	case err := <-answered:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("an admin with a known key waited for another key")
	}
	close(release)
	<-done
}

func TestLocalAdmin(t *testing.T) {
	if email, err := LocalAdmin("me@localhost").Email(requestWith("")); err != nil || email != "me@localhost" {
		t.Errorf("Email = %q, %v", email, err)
	}
}

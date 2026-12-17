package jwtx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestIssueVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	s := NewSigner(priv, 10*time.Minute)
	tok, _, err := s.Issue(42, []string{"admin"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewStaticVerifier(pub).Verify(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.UserID != 42 || !c.HasRole("admin") {
		t.Fatalf("claims = %+v", c)
	}
}

func TestVerifyRejects(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	s := NewSigner(priv, time.Minute)

	tok, _, _ := s.Issue(1, nil, time.Now())
	if _, err := NewStaticVerifier(otherPub).Verify(context.Background(), tok); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wrong key: err = %v", err)
	}
	old, _, _ := s.Issue(1, nil, time.Now().Add(-time.Hour))
	if _, err := NewStaticVerifier(priv.Public().(ed25519.PublicKey)).Verify(context.Background(), old); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expired: err = %v", err)
	}
}

func TestJWKSRefreshIsThrottled(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = fmt.Fprintf(w, `{"keys":[{"kid":%q,"crv":"Ed25519","x":%q}]}`, KeyID(pub), base64.RawURLEncoding.EncodeToString(pub))
	}))
	defer srv.Close()
	v := NewJWKSVerifier(srv.URL)
	good, _, _ := NewSigner(priv, time.Minute).Issue(1, nil, time.Now())
	if _, err := v.Verify(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	// Tokens with forged kids must not each trigger a fetch.
	forged := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.RegisteredClaims{Issuer: Issuer, Subject: "1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))})
	for i := range 50 {
		forged.Header["kid"] = fmt.Sprint("forged-", i)
		tok, _ := forged.SignedString(priv)
		if _, err := v.Verify(context.Background(), tok); err == nil {
			t.Fatal("forged kid accepted")
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("jwks fetched %d times, want 1", n)
	}
}

func TestJWKSDownIsUnavailable(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	tok, _, _ := NewSigner(priv, time.Minute).Issue(1, nil, time.Now())
	_, err := NewJWKSVerifier("http://127.0.0.1:1/jwks").Verify(context.Background(), tok)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

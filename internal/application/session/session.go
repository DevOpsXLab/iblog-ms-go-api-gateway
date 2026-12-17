// Package session keeps what the monolith-compatible API needs between
// requests. Clients hold one session token (the access token); the refresh
// token stays here, keyed by a hash of that token. Stream tickets let an
// EventSource, which cannot send headers, act as the user for 30 seconds.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"
)

// Store is a key/value store with expiry (Redis).
type Store interface {
	Put(ctx context.Context, key, value string, ttl time.Duration) error
	// Take returns and deletes key; ok=false when it is absent or expired.
	Take(ctx context.Context, key string) (value string, ok bool, err error)
	Delete(ctx context.Context, key string) error
}

// TicketTTL is how long a stream ticket can be redeemed.
const TicketTTL = 30 * time.Second

type Service struct{ Store Store }

func refreshKey(access string) string {
	sum := sha256.Sum256([]byte(access))
	return "gateway:compat:session:" + hex.EncodeToString(sum[:])
}

func ticketKey(t string) string { return "gateway:compat:ticket:" + t }

// Remember keeps refresh behind access until the refresh token expires.
func (s Service) Remember(ctx context.Context, access, refresh string, refreshExpires time.Time) error {
	ttl := time.Until(refreshExpires)
	if ttl <= 0 {
		ttl = time.Hour
	}
	return s.Store.Put(ctx, refreshKey(access), refresh, ttl)
}

// Take hands back (once) the refresh token behind access.
func (s Service) Take(ctx context.Context, access string) (string, bool, error) {
	return s.Store.Take(ctx, refreshKey(access))
}

// Forget drops the refresh token behind access.
func (s Service) Forget(ctx context.Context, access string) error {
	return s.Store.Delete(ctx, refreshKey(access))
}

// IssueTicket stores token behind a fresh single-use ticket.
func (s Service) IssueTicket(ctx context.Context, token string) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	t := base64.RawURLEncoding.EncodeToString(b)
	return t, s.Store.Put(ctx, ticketKey(t), token, TicketTTL)
}

// RedeemTicket returns the token behind ticket, once.
func (s Service) RedeemTicket(ctx context.Context, ticket string) (string, bool, error) {
	if ticket == "" {
		return "", false, nil
	}
	return s.Store.Take(ctx, ticketKey(ticket))
}

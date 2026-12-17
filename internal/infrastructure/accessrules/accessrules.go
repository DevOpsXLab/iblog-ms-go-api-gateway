// Package accessrules keeps a copy of identity's access policies for the
// gateway's app.access gate, refreshed in the background.
package accessrules

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/metadata"

	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/domain/policy"
)

// Every is how often the policies are fetched again.
const Every = 30 * time.Second

type Store struct {
	Client        identityv1.AccessServiceClient
	InternalToken string
	Log           *slog.Logger
	policies      atomic.Pointer[[]policy.Policy]
}

// Policies returns the last fetched policies; ok=false before the first
// successful fetch.
func (s *Store) Policies() ([]policy.Policy, bool) {
	p := s.policies.Load()
	if p == nil {
		return nil, false
	}
	return *p, true
}

// Run fetches now and then every Every until ctx ends. Failures keep the
// last good copy.
func (s *Store) Run(ctx context.Context) {
	t := time.NewTicker(Every)
	defer t.Stop()
	for {
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			s.Log.WarnContext(ctx, "access policies refresh", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Store) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "x-internal-token", s.InternalToken)
	res, err := s.Client.GetAccessRules(ctx, &identityv1.GetAccessRulesRequest{})
	if err != nil {
		return err
	}
	out := make([]policy.Policy, 0, len(res.GetPolicies()))
	for _, p := range res.GetPolicies() {
		x := policy.Policy{Name: p.GetName(), Resource: p.GetResource(), Action: p.GetAction(), Effect: p.GetEffect(),
			Priority: int(p.GetPriority()), Roles: p.GetRoles()}
		if raw := p.GetRootJson(); raw != "" {
			x.Root = &policy.Group{}
			if err := json.Unmarshal([]byte(raw), x.Root); err != nil {
				// A policy that cannot be read must not be skipped silently:
				// keep the last good copy.
				return err
			}
		}
		out = append(out, x)
	}
	s.policies.Store(&out)
	return nil
}

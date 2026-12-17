// Package app wires the gateway: config, upstream connections, Redis, the
// /v1 transcoder, the /api compat handler and the router.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"

	analyticsv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/analytics/v1"
	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
	moderationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/moderation/v1"
	notificationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/notification/v1"
	publicationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/publication/v1"
	socialv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/social/v1"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/app/config"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/application/session"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/accessrules"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/jwtx"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/redisstore"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/upstream"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/compat"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/middleware"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/router"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/transcoder"
)

// Run serves until ctx ends, then shuts down gracefully.
func Run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	ropt, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return err
	}
	rdb := redis.NewClient(ropt)
	defer rdb.Close()

	conns, err := upstream.Dial(upstream.Addrs{
		Identity: cfg.IdentityAddr, Content: cfg.ContentAddr, Publication: cfg.PublicationAddr,
		Engagement: cfg.EngagementAddr, Social: cfg.SocialAddr, Notification: cfg.NotificationAddr,
		Moderation: cfg.ModerationAddr, Analytics: cfg.AnalyticsAddr,
	}, log)
	if err != nil {
		return err
	}
	defer conns.Close()

	v1, err := transcoder.New(ctx, transcoder.Conns{
		Identity: conns.Identity, Content: conns.Content, Publication: conns.Publication,
		Engagement: conns.Engagement, Social: conns.Social, Notification: conns.Notification,
		Moderation: conns.Moderation, Analytics: conns.Analytics,
	})
	if err != nil {
		return err
	}
	media, err := upstream.Media(cfg.MediaURL, func(w http.ResponseWriter, err error) {
		log.Warn("media upstream failed", "err", err)
		middleware.WriteError(w, http.StatusBadGateway, "upstream.unavailable", "media service unavailable")
	})
	if err != nil {
		return err
	}

	h := &compat.Handler{
		C:             clients(conns),
		Sessions:      session.Service{Store: redisstore.Store{RDB: rdb}},
		Log:           log,
		InternalToken: cfg.InternalToken,
		Uploads:       media,
		Caller:        middleware.Caller,
		Config:        compat.PublicConfig{CaptchaSiteKey: cfg.CaptchaSiteKey, Analytics: conns.Analytics != nil},
		PublicURL:     cfg.PublicURL,
	}

	loc, err := time.LoadLocation(cfg.AccessTimezone)
	if err != nil {
		return fmt.Errorf("ACCESS_TIMEZONE: %w", err)
	}
	var rules *accessrules.Store
	if h.C.Access != nil {
		rules = &accessrules.Store{Client: h.C.Access, InternalToken: cfg.InternalToken, Log: log}
		go rules.Run(ctx)
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: router.New(router.Deps{
			Log: log, Redis: rdb, Verifier: jwtx.NewJWKSVerifier(cfg.JWKSURL),
			V1: v1, Media: media, Compat: h, Policies: policySource(rules), Location: loc,
			CORSOrigins: cfg.CORSOrigins, RateLimit: cfg.RateLimit, AuthRateLimit: cfg.AuthRateLimit,
			TrustProxy: cfg.TrustProxy, RequestTimeout: cfg.RequestTimeout, UploadTimeout: cfg.UploadTimeout,
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("gateway listening", "addr", cfg.HTTPAddr)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

// clients builds a client per deployed service; the rest stay nil.
func clients(c *upstream.Conns) compat.Clients {
	var cl compat.Clients
	if c.Identity != nil {
		cl.Identity = identityv1.NewIdentityServiceClient(c.Identity)
		cl.Access = identityv1.NewAccessServiceClient(c.Identity)
	}
	if c.Content != nil {
		cl.Content = contentv1.NewContentServiceClient(c.Content)
	}
	if c.Publication != nil {
		cl.Publication = publicationv1.NewPublicationServiceClient(c.Publication)
	}
	if c.Engagement != nil {
		cl.Engagement = engagementv1.NewEngagementServiceClient(c.Engagement)
	}
	if c.Social != nil {
		cl.Social = socialv1.NewSocialServiceClient(c.Social)
	}
	if c.Notification != nil {
		cl.Notification = notificationv1.NewNotificationServiceClient(c.Notification)
	}
	if c.Moderation != nil {
		cl.Moderation = moderationv1.NewModerationServiceClient(c.Moderation)
	}
	if c.Analytics != nil {
		cl.Analytics = analyticsv1.NewAnalyticsServiceClient(c.Analytics)
	}
	return cl
}

// policySource keeps a nil *Store from becoming a non-nil interface.
func policySource(s *accessrules.Store) middleware.PolicySource {
	if s == nil {
		return nil
	}
	return s
}

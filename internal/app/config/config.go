// Package config loads the gateway's settings.
package config

import (
	"time"

	"github.com/caarlos0/env/v11"
)

type Config struct {
	HTTPAddr string `env:"HTTP_ADDR" envDefault:":8080"`
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`

	// Upstreams. Empty means the service is not deployed yet: its routes 503.
	IdentityAddr     string `env:"IDENTITY_GRPC_ADDR,required"`
	ContentAddr      string `env:"CONTENT_GRPC_ADDR"`
	PublicationAddr  string `env:"PUBLICATION_GRPC_ADDR"`
	EngagementAddr   string `env:"ENGAGEMENT_GRPC_ADDR"`
	SocialAddr       string `env:"SOCIAL_GRPC_ADDR"`
	NotificationAddr string `env:"NOTIFICATION_GRPC_ADDR"`
	ModerationAddr   string `env:"MODERATION_GRPC_ADDR"`
	AnalyticsAddr    string `env:"ANALYTICS_GRPC_ADDR"`
	MediaURL         string `env:"MEDIA_HTTP_URL"` // e.g. http://media:8080

	// InternalToken is the shared secret for internal RPCs (users by id).
	InternalToken string `env:"INTERNAL_TOKEN"`
	// PublicURL is the site address used in RSS, sitemap and prerender.
	PublicURL      string `env:"PUBLIC_URL" envDefault:"http://localhost:3000"`
	CaptchaSiteKey string `env:"CAPTCHA_SITE_KEY"`
	// AccessTimezone is the clock env.time policies are written in.
	AccessTimezone string `env:"ACCESS_TIMEZONE" envDefault:"UTC"`

	JWKSURL  string `env:"JWKS_URL,required"`
	RedisURL string `env:"REDIS_URL,required"`

	CORSOrigins []string `env:"CORS_ORIGINS" envSeparator:","`
	// Requests per minute per client (user id when signed in, else IP).
	RateLimit     int `env:"RATE_LIMIT" envDefault:"300"`
	AuthRateLimit int `env:"AUTH_RATE_LIMIT" envDefault:"20"` // /v1/auth/* per IP
	// TrustProxy makes the client IP come from X-Forwarded-For (behind a LB).
	TrustProxy bool `env:"TRUST_PROXY" envDefault:"false"`

	RequestTimeout time.Duration `env:"REQUEST_TIMEOUT" envDefault:"10s"`
	UploadTimeout  time.Duration `env:"UPLOAD_TIMEOUT" envDefault:"60s"`
}

func Load() (Config, error) {
	var c Config
	err := env.Parse(&c)
	return c, err
}

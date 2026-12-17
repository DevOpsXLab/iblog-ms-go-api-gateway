// Package upstream connects the gateway to the services: one gRPC
// connection per service, and a reverse proxy to media's HTTP uploads.
package upstream

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Addrs are the service addresses; an empty one means not deployed.
type Addrs struct {
	Identity, Content, Publication, Engagement, Social, Notification, Moderation, Analytics string
	MediaURL                                                                                string
}

// Conns holds one connection per deployed service (nil otherwise).
type Conns struct {
	Identity, Content, Publication, Engagement, Social, Notification, Moderation, Analytics *grpc.ClientConn
	all                                                                                     []*grpc.ClientConn
}

// Dial connects to every configured service. Connections are lazy: a
// service that is down fails its calls, not the gateway's start.
func Dial(a Addrs, log *slog.Logger) (*Conns, error) {
	c := &Conns{}
	for _, s := range []struct {
		name, addr string
		dst        **grpc.ClientConn
	}{
		{"identity", a.Identity, &c.Identity}, {"content", a.Content, &c.Content},
		{"publication", a.Publication, &c.Publication}, {"engagement", a.Engagement, &c.Engagement},
		{"social", a.Social, &c.Social}, {"notification", a.Notification, &c.Notification},
		{"moderation", a.Moderation, &c.Moderation}, {"analytics", a.Analytics, &c.Analytics},
	} {
		if s.addr == "" {
			log.Warn("upstream not configured; its routes answer 404/503", "service", s.name)
			continue
		}
		conn, err := grpc.NewClient(s.addr,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithStatsHandler(otelgrpc.NewClientHandler()))
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("%s: %w", s.name, err)
		}
		*s.dst = conn
		c.all = append(c.all, conn)
	}
	return c, nil
}

func (c *Conns) Close() {
	for _, conn := range c.all {
		_ = conn.Close()
	}
}

// Media proxies uploads to media-service; nil when it is not configured.
// onError writes the gateway's error for a failed upstream.
func Media(rawURL string, onError func(http.ResponseWriter, error)) (http.Handler, error) {
	if rawURL == "" {
		return nil, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("media url: %w", err)
	}
	p := httputil.NewSingleHostReverseProxy(u)
	p.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) { onError(w, err) }
	return p, nil
}

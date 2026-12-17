// Package transcoder serves /v1: REST in, gRPC out, from the proto http
// annotations, with service errors mapped to {"code","message"}.
package transcoder

import (
	"context"
	"net/http"
	"strings"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	analyticsv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/analytics/v1"
	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
	moderationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/moderation/v1"
	notificationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/notification/v1"
	publicationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/publication/v1"
	socialv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/social/v1"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/middleware"
)

// Conns are the service connections; nil ones are not mounted, so their
// routes answer 404.
type Conns struct {
	Identity, Content, Publication, Engagement, Social, Notification, Moderation, Analytics *grpc.ClientConn
}

type register func(context.Context, *runtime.ServeMux, *grpc.ClientConn) error

// New builds the REST to gRPC transcoder for /v1 from the proto http
// annotations.
func New(ctx context.Context, c Conns) (http.Handler, error) {
	gw := runtime.NewServeMux(
		runtime.WithErrorHandler(errorHandler),
		runtime.WithRoutingErrorHandler(routingErrorHandler),
		runtime.WithMetadata(func(_ context.Context, r *http.Request) metadata.MD {
			md := metadata.Pairs("x-request-id", r.Header.Get("X-Request-Id"))
			if e := middleware.EnvJSON(r.Context()); e != "" {
				md.Set(middleware.EnvHeader, e)
			}
			return md
		}),
		// Clients must not set env.* themselves (Grpc-Metadata-X-Access-Env).
		runtime.WithIncomingHeaderMatcher(func(key string) (string, bool) {
			if strings.EqualFold(key, "Grpc-Metadata-"+middleware.EnvHeader) {
				return "", false
			}
			return runtime.DefaultHeaderMatcher(key)
		}),
	)
	for _, m := range []struct {
		conn *grpc.ClientConn
		reg  register
	}{
		{c.Identity, identityv1.RegisterIdentityServiceHandler},
		{c.Identity, identityv1.RegisterAccessServiceHandler},
		{c.Content, contentv1.RegisterContentServiceHandler},
		{c.Publication, publicationv1.RegisterPublicationServiceHandler},
		{c.Engagement, engagementv1.RegisterEngagementServiceHandler},
		{c.Social, socialv1.RegisterSocialServiceHandler},
		{c.Notification, notificationv1.RegisterNotificationServiceHandler},
		{c.Moderation, moderationv1.RegisterModerationServiceHandler},
		{c.Analytics, analyticsv1.RegisterAnalyticsServiceHandler},
	} {
		if m.conn == nil {
			continue
		}
		if err := m.reg(ctx, gw, m.conn); err != nil {
			return nil, err
		}
	}
	return blockInternal(gw), nil
}

// blockInternal hides routes meant only for service-to-service calls.
func blockInternal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasSuffix(p, ":can-publish") || p == "/v1/posts:refs" || p == "/v1/users:batch" {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var httpStatus = map[codes.Code]int{
	codes.InvalidArgument:    http.StatusBadRequest,
	codes.NotFound:           http.StatusNotFound,
	codes.AlreadyExists:      http.StatusConflict,
	codes.Unauthenticated:    http.StatusUnauthorized,
	codes.PermissionDenied:   http.StatusForbidden,
	codes.Unavailable:        http.StatusServiceUnavailable,
	codes.DeadlineExceeded:   http.StatusGatewayTimeout,
	codes.ResourceExhausted:  http.StatusTooManyRequests,
	codes.FailedPrecondition: http.StatusConflict,
}

// errorHandler turns gRPC status into {"code","message"}. Services put
// "<code>: <message>" in the status message (see grpcx).
func errorHandler(_ context.Context, _ *runtime.ServeMux, _ runtime.Marshaler, w http.ResponseWriter, _ *http.Request, err error) {
	s := status.Convert(err)
	code, msg, ok := strings.Cut(s.Message(), ": ")
	if !ok || strings.ContainsAny(code, " ,") {
		code, msg = strings.ToLower(s.Code().String()), s.Message()
	}
	st, known := httpStatus[s.Code()]
	if !known {
		st, code, msg = http.StatusInternalServerError, "internal", "internal error"
	}
	if s.Code() == codes.Unavailable {
		code, msg = "upstream_unavailable", "service unavailable, try again"
	}
	middleware.WriteError(w, st, code, msg)
}

// routingErrorHandler answers requests that match no route (404), a route
// with another method (405) or a malformed path parameter (400).
func routingErrorHandler(_ context.Context, _ *runtime.ServeMux, _ runtime.Marshaler, w http.ResponseWriter, _ *http.Request, st int) {
	code := map[int]string{http.StatusNotFound: "not_found", http.StatusMethodNotAllowed: "method_not_allowed"}[st]
	if code == "" {
		st, code = http.StatusBadRequest, "bad_request"
	}
	middleware.WriteError(w, st, code, strings.ToLower(http.StatusText(st)))
}

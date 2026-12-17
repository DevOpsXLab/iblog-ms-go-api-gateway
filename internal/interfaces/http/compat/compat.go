// Package compat serves the monolith's REST API (/api/*) on top of the
// services, so the existing web, admin and mobile clients keep working while
// they move to /v1. It speaks the monolith's contract: {"data","meta"}
// envelopes, snake_case fields, numeric ids, slugs and usernames in paths,
// RFC 9457 problem details, a single session token and server-sent events.
//
// It owns no data. Slugs and usernames are resolved through the services;
// the only state is the session service's: refresh tokens behind session
// tokens, and stream tickets.
package compat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/iBlog/iblog-ms-go-api-gateway/internal/application/session"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/middleware"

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
)

// Clients are the services compat calls. A nil client means that service is
// not deployed; its routes answer 503.
type Clients struct {
	Identity     identityv1.IdentityServiceClient
	Access       identityv1.AccessServiceClient
	Content      contentv1.ContentServiceClient
	Publication  publicationv1.PublicationServiceClient
	Engagement   engagementv1.EngagementServiceClient
	Social       socialv1.SocialServiceClient
	Notification notificationv1.NotificationServiceClient
	Moderation   moderationv1.ModerationServiceClient
	Analytics    analyticsv1.AnalyticsServiceClient
}

// Handler serves /api/*.
type Handler struct {
	C        Clients
	Sessions session.Service
	Log      *slog.Logger
	// InternalToken lets compat call internal RPCs (users by id) the way
	// services call each other.
	InternalToken string
	// Uploads proxies /api/uploads to media (nil: not deployed).
	Uploads http.Handler
	// Caller returns the verified user id the edge put in the request.
	Caller func(context.Context) int64
	// Config is served at /api/config.
	Config PublicConfig
	// PublicURL is the site address used in feeds.
	PublicURL string
	// Now is the clock (tests).
	Now func() time.Time
}

// PublicConfig is what clients need before signing in.
type PublicConfig struct {
	CaptchaSiteKey string `json:"captcha_site_key"`
	Analytics      bool   `json:"analytics"`
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now().UTC()
}

// rpc returns a context for a service call made on behalf of r: the
// caller's token and request id travel with it.
func rpc(r *http.Request) context.Context {
	md := metadata.Pairs("x-request-id", r.Header.Get("X-Request-Id"))
	if a := r.Header.Get("Authorization"); a != "" {
		md.Set("authorization", a)
	}
	if e := middleware.EnvJSON(r.Context()); e != "" {
		md.Set(middleware.EnvHeader, e)
	}
	return metadata.NewOutgoingContext(r.Context(), md)
}

// internal adds the service token, for internal RPCs.
func (h *Handler) internal(ctx context.Context) context.Context {
	if h.InternalToken == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "x-internal-token", h.InternalToken)
}

func (h *Handler) viewer(r *http.Request) int64 {
	if h.Caller == nil {
		return 0
	}
	return h.Caller(r.Context())
}

// requireUser answers 401 for anonymous callers.
func (h *Handler) requireUser(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id := h.viewer(r)
	if id == 0 {
		problem(w, r, http.StatusUnauthorized, "unauthorized", "sign in required")
		return 0, false
	}
	return id, true
}

// Responses.

type envelope struct {
	Data any `json:"data"`
	Meta any `json:"meta,omitempty"`
}

// Meta is list paging. Services page by cursor; page stays 0.
type Meta struct {
	Page       int    `json:"page,omitempty"`
	Limit      int    `json:"limit"`
	Total      int    `json:"total"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

func pageMeta(limit, n int, next string) Meta {
	return Meta{Limit: limit, Total: n, NextCursor: next, HasMore: next != ""}
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func data(w http.ResponseWriter, code int, v any) { writeJSON(w, code, envelope{Data: v}) }

// page writes a list; nil lists are [], never null.
func page[T any](w http.ResponseWriter, items []T, m Meta) {
	if items == nil {
		items = []T{}
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: m})
}

func noContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// Problem is RFC 9457 problem details as the monolith wrote them.
type Problem struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Detail    string `json:"detail,omitempty"`
	Instance  string `json:"instance,omitempty"`
	Code      string `json:"code"`
	RequestID string `json:"request_id,omitempty"`
}

func problem(w http.ResponseWriter, r *http.Request, st int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(st)
	_ = json.NewEncoder(w).Encode(Problem{
		Type: "about:blank", Title: http.StatusText(st), Status: st, Detail: detail,
		Instance: r.URL.Path, Code: code, RequestID: r.Header.Get("X-Request-Id"),
	})
}

var grpcHTTP = map[codes.Code]int{
	codes.InvalidArgument:    http.StatusBadRequest,
	codes.NotFound:           http.StatusNotFound,
	codes.AlreadyExists:      http.StatusConflict,
	codes.FailedPrecondition: http.StatusConflict,
	codes.Unauthenticated:    http.StatusUnauthorized,
	codes.PermissionDenied:   http.StatusForbidden,
	codes.ResourceExhausted:  http.StatusTooManyRequests,
	codes.Unavailable:        http.StatusServiceUnavailable,
	codes.DeadlineExceeded:   http.StatusGatewayTimeout,
}

// fail turns a service error into problem details. Services put
// "<code>: <message>" in the status message; anything else is internal and
// its text is not shown.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var pe *pathError
	if errors.As(err, &pe) {
		problem(w, r, pe.status, pe.code, pe.detail)
		return
	}
	s := status.Convert(err)
	st, ok := grpcHTTP[s.Code()]
	if !ok {
		h.Log.ErrorContext(r.Context(), "compat upstream", "path", r.URL.Path, "err", err)
		problem(w, r, http.StatusInternalServerError, "internal", "something went wrong")
		return
	}
	code, msg, found := strings.Cut(s.Message(), ": ")
	if !found || strings.ContainsAny(code, " ,") {
		code, msg = strings.ToLower(s.Code().String()), s.Message()
	}
	if s.Code() == codes.Unavailable {
		code, msg = "upstream_unavailable", "service unavailable, try again"
	}
	problem(w, r, st, code, msg)
}

// pathError is a request problem found in compat itself.
type pathError struct {
	status       int
	code, detail string
}

func (e *pathError) Error() string { return e.code + ": " + e.detail }

func notFound(what string) error {
	return &pathError{http.StatusNotFound, what + ".not_found", what + " not found"}
}

func badRequest(detail string) error {
	return &pathError{http.StatusBadRequest, "bad_request", detail}
}

var errNotDeployed = &pathError{http.StatusServiceUnavailable, "upstream_unavailable", "service unavailable, try again"}

// Requests.

const maxJSONBody = 1 << 20

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody)).Decode(v); err != nil {
		problem(w, r, http.StatusBadRequest, "bad_request", "invalid json")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		problem(w, r, http.StatusBadRequest, "bad_request", "bad id")
		return 0, false
	}
	return id, true
}

// paging reads ?limit= and ?cursor=. Offset pages (?page=) have no service
// equivalent; clients follow next_cursor.
func paging(r *http.Request) (int32, string) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}
	return int32(min(limit, 100)), r.URL.Query().Get("cursor")
}

func qInt(r *http.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	return n
}

// decodeOptional reads a JSON body when there is one.
func decodeOptional(r *http.Request, v any) error {
	if r.ContentLength == 0 {
		return nil
	}
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxJSONBody)).Decode(v)
}

// withBearer is a service context carrying token instead of the request's.
func withBearer(ctx context.Context, token string) context.Context {
	return metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+token))
}

// subject reads the user id from a token compat has just been handed by
// identity (no need to verify what it received over its own channel).
func subject(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var c struct {
		Sub string `json:"sub"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return 0
	}
	id, _ := strconv.ParseInt(c.Sub, 10, 64)
	return id
}

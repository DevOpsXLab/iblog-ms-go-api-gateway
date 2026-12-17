// Package middleware is the gateway's request pipeline: recovery, request
// ids, access log, CORS, rate limits, token checks and timeouts.
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/iBlog/iblog-ms-go-api-gateway/internal/domain/policy"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/jwtx"
)

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain applies mws so the first one runs first.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// WriteError writes the gateway's JSON error shape, the same one upstream
// errors are mapped to.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
}

func Recover(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if v := recover(); v != nil {
					log.ErrorContext(r.Context(), "panic", "path", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
					WriteError(w, http.StatusInternalServerError, "internal", "internal error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// RequestID keeps a client-sent X-Request-Id or makes one, and returns it.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Request-Id")
			if id == "" || len(id) > 64 {
				b := make([]byte, 12)
				_, _ = rand.Read(b)
				id = hex.EncodeToString(b)
				r.Header.Set("X-Request-Id", id)
			}
			w.Header().Set("X-Request-Id", id)
			next.ServeHTTP(w, r)
		})
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (s *statusWriter) WriteHeader(c int) { s.status = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach the connection (SSE deadlines).
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func AccessLog(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r)
			log.InfoContext(r.Context(), "request", "method", r.Method, "path", r.URL.Path, "status", sw.status,
				"bytes", sw.bytes, "ms", time.Since(start).Milliseconds(), "request_id", r.Header.Get("X-Request-Id"))
		})
	}
}

// CORS allows the listed origins (exact match) to call the API with credentials.
func CORS(origins []string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if o := r.Header.Get("Origin"); o != "" && slices.Contains(origins, o) {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", o)
				h.Set("Access-Control-Allow-Credentials", "true")
				h.Add("Vary", "Origin")
				if r.Method == http.MethodOptions {
					h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
					h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-Id")
					h.Set("Access-Control-Max-Age", "600")
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

type ctxKey struct{}

// Caller returns the verified user id set by Auth (0 = anonymous).
func Caller(ctx context.Context) int64 {
	if c := claims(ctx); c != nil {
		return c.UserID
	}
	return 0
}

func claims(ctx context.Context) *jwtx.Claims {
	c, _ := ctx.Value(ctxKey{}).(*jwtx.Claims)
	return c
}

// Auth verifies a Bearer token when one is sent. A bad, expired or revoked
// token is refused here; a missing one passes as anonymous and each service
// decides. The header is forwarded so services verify again (zero trust).
// Paths in passThrough take a possibly expired token on purpose (session
// refresh and logout); the token is not checked here.
func Auth(v *jwtx.Verifier, rdb redis.UniversalClient, log *slog.Logger, passThrough ...string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := r.Header.Get("Authorization")
			if raw == "" || slices.Contains(passThrough, r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			tok, ok := strings.CutPrefix(raw, "Bearer ")
			if !ok {
				WriteError(w, http.StatusUnauthorized, "auth.invalid", "Authorization must be a Bearer token")
				return
			}
			c, err := v.Verify(r.Context(), tok)
			if errors.Is(err, jwtx.ErrUnavailable) {
				log.WarnContext(r.Context(), "token keys unavailable", "err", err)
				WriteError(w, http.StatusServiceUnavailable, "auth.unavailable", "cannot check the token now, try again")
				return
			}
			if err != nil {
				WriteError(w, http.StatusUnauthorized, "auth.invalid", "invalid or expired token")
				return
			}
			// identity writes identity:revoked_before:{uid} on logout-all and bans.
			before, err := rdb.Get(r.Context(), "identity:revoked_before:"+strconv.FormatInt(c.UserID, 10)).Int64()
			switch {
			case err == nil && c.IssuedAt != nil && c.IssuedAt.Unix() < before:
				WriteError(w, http.StatusUnauthorized, "auth.revoked", "session ended, sign in again")
				return
			case err != nil && err != redis.Nil:
				// Redis down: tokens expire in minutes, so fail open and log.
				log.WarnContext(r.Context(), "revocation check unavailable", "err", err)
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
		})
	}
}

// limiter counts requests per key per minute in Redis (fixed window).
// Redis errors fail open.
type limiter struct {
	rdb redis.UniversalClient
	log *slog.Logger
}

func (l limiter) allow(w http.ResponseWriter, r *http.Request, key string, limit int) bool {
	k := "gateway:rl:" + key + ":" + strconv.FormatInt(time.Now().Unix()/60, 10)
	n, err := l.rdb.Incr(r.Context(), k).Result()
	if err != nil {
		l.log.WarnContext(r.Context(), "rate limit unavailable", "err", err)
		return true
	}
	if n == 1 {
		l.rdb.Expire(r.Context(), k, 2*time.Minute)
	}
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(max(0, int64(limit)-n), 10))
	if n <= int64(limit) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests, slow down")
	return false
}

// IPRateLimit runs before Auth, so floods of bad tokens are counted too.
// Every request is counted per IP (with headroom for shared NATs), and auth
// endpoints get a stricter per-IP limit against credential stuffing.
func IPRateLimit(rdb redis.UniversalClient, perMin, authPerMin int, trustProxy bool, log *slog.Logger) Middleware {
	l := limiter{rdb, log}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := clientIP(r, trustProxy)
			if (strings.HasPrefix(r.URL.Path, "/v1/auth/") || strings.HasPrefix(r.URL.Path, "/api/auth/")) && !l.allow(w, r, "auth:"+ip, authPerMin) {
				return
			}
			if !l.allow(w, r, "ip:"+ip, perMin*ipHeadroom) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ipHeadroom lets several signed-in users share one IP before the per-IP
// limit bites; each of them still has their own per-user limit.
const ipHeadroom = 5

// UserRateLimit runs after Auth and counts signed-in users by id.
func UserRateLimit(rdb redis.UniversalClient, perMin int, log *slog.Logger) Middleware {
	l := limiter{rdb, log}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if uid := Caller(r.Context()); uid != 0 && !l.allow(w, r, "user:"+strconv.FormatInt(uid, 10), perMin) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Timeout bounds a request; uploads get their own, longer budget, and
// server-sent event streams (paths ending in /stream) are not bounded.
func Timeout(d, upload time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/stream") {
				next.ServeHTTP(w, r)
				return
			}
			t := d
			if strings.HasPrefix(r.URL.Path, "/v1/uploads") || strings.HasPrefix(r.URL.Path, "/api/uploads") {
				t = upload
			}
			ctx, cancel := context.WithTimeout(r.Context(), t)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		// The trusted proxy appends the address it saw; anything to its left
		// was sent by the client and may be forged.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(xff[strings.LastIndex(xff, ",")+1:])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// PolicySource holds the access policies (identity's, refreshed).
type PolicySource interface {
	Policies() ([]policy.Policy, bool)
}

// EnvHeader carries the request's env.* attributes (JSON) to services, so
// the access policies they decide see the same ip and clock as the gate.
const EnvHeader = "x-access-env"

type envKey struct{}

// Env returns the env.* attributes AccessGate computed for the request (nil
// without the gate).
func Env(ctx context.Context) map[string]any {
	e, _ := ctx.Value(envKey{}).(map[string]any)
	return e
}

// EnvJSON is Env encoded for EnvHeader ("" without the gate).
func EnvJSON(ctx context.Context) string {
	e := Env(ctx)
	if e == nil {
		return ""
	}
	b, _ := json.Marshal(e)
	return string(b)
}

// environment is what ABAC conditions see as env.*, as the monolith had it:
// ip, time "HH:MM", weekday "mon".."sun" and date "2006-01-02" in loc, now
// (RFC 3339 UTC), method, and origin ("" for non-browser clients).
func environment(r *http.Request, trustProxy bool, loc *time.Location, now time.Time) map[string]any {
	local := now.In(loc)
	return map[string]any{
		"ip": clientIP(r, trustProxy), "time": local.Format("15:04"),
		"weekday": strings.ToLower(local.Weekday().String()[:3]), "date": local.Format(time.DateOnly),
		"now": now.UTC().Format(time.RFC3339), "method": r.Method, "origin": r.Header.Get("Origin"),
	}
}

// AccessGate decides app.access for every signed-in request, as the
// monolith's Guard did: deny policies close the API by network or time, for
// the roles they are bound to; with no matching policy the app.access
// permission decides. Anonymous requests pass. Before the first policy fetch
// it fails open (and logs), so a cold start does not lock everyone out.
// It also records the request's env.* for the services (Env).
func AccessGate(src PolicySource, trustProxy bool, loc *time.Location, log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			env := environment(r, trustProxy, loc, time.Now())
			r = r.WithContext(context.WithValue(r.Context(), envKey{}, env))
			c := claims(r.Context())
			if c == nil {
				next.ServeHTTP(w, r)
				return
			}
			ps, ok := src.Policies()
			if !ok {
				log.WarnContext(r.Context(), "access policies not loaded yet; gate open")
				next.ServeHTTP(w, r)
				return
			}
			can := c.Can
			if len(c.Perms) == 0 {
				// Tokens from before permissions were in tokens (at most
				// ACCESS_TTL old): fall back to allowing, policies still apply.
				can = func(string) bool { return true }
			}
			roles := append([]string{"user"}, c.Roles...)
			d := policy.Decide(policy.Request{
				UserID: c.UserID, Roles: roles, Can: can, Resource: "app", Action: "access", Env: env,
			}, ps)
			if !d.Allowed {
				WriteError(w, http.StatusForbidden, "access.denied", "access is closed for you right now")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

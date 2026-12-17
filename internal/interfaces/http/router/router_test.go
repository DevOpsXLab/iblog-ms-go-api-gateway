package router

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/jwtx"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/compat"
)

func TestRoutes(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	v1 := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := New(Deps{
		Log: log, Redis: redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 50 * time.Millisecond, MaxRetries: -1}), Verifier: jwtx.NewStaticVerifier(),
		V1: v1, Compat: &compat.Handler{Log: log, Caller: func(context.Context) int64 { return 0 }},
		RateLimit: 100, AuthRateLimit: 100, RequestTimeout: time.Second, UploadTimeout: time.Second,
	})
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/healthz", 200},
		{"GET", "/api/healthz", 200},
		{"GET", "/api/config", 200},
		{"GET", "/v1/posts", http.StatusTeapot},
		{"GET", "/api/nope", 404},
		{"POST", "/api/posts/import", 401},
		{"GET", "/api/me", 401},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
}

package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/iBlog/iblog-ms-go-api-gateway/internal/domain/policy"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/jwtx"
)

func TestCORS(t *testing.T) {
	h := CORS([]string{"https://iblog.uz"})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	r := httptest.NewRequest(http.MethodOptions, "/v1/posts", nil)
	r.Header.Set("Origin", "https://iblog.uz")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "https://iblog.uz" {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}
	r.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unknown origin allowed")
	}
}

func TestClientIPIgnoresForgedHops(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:5000"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got := clientIP(r, true); got != "203.0.113.9" {
		t.Fatalf("trusted proxy: %q", got)
	}
	if got := clientIP(r, false); got != "10.0.0.2" {
		t.Fatalf("no proxy: %q", got)
	}
}

type staticPolicies []policy.Policy

func (s staticPolicies) Policies() ([]policy.Policy, bool) { return s, s != nil }

func TestAccessGate(t *testing.T) {
	deny := policy.Policy{Name: "office", Resource: "app", Action: "access", Effect: "deny", Priority: 1, Roles: []string{"moderator"},
		Root: &policy.Group{Operator: "and", Conditions: []policy.Condition{{Field: "env.ip", Operator: "not_in", Value: []string{"10.0.0.1"}}}}}
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	run := func(src PolicySource, c *jwtx.Claims, ip string) int {
		r := httptest.NewRequest("GET", "/api/me", nil)
		r.RemoteAddr = ip + ":1234"
		if c != nil {
			r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, c))
		}
		rec := httptest.NewRecorder()
		AccessGate(src, false, time.UTC, slog.New(slog.DiscardHandler))(ok).ServeHTTP(rec, r)
		return rec.Code
	}
	mod := &jwtx.Claims{UserID: 2, Roles: []string{"moderator"}, Perms: []string{"app.access"}}
	user := &jwtx.Claims{UserID: 3, Perms: []string{"app.access"}}
	for _, c := range []struct {
		name string
		src  PolicySource
		c    *jwtx.Claims
		ip   string
		want int
	}{
		{"anonymous", staticPolicies{deny}, nil, "8.8.8.8", 200},
		{"moderator in office", staticPolicies{deny}, mod, "10.0.0.1", 200},
		{"moderator outside", staticPolicies{deny}, mod, "8.8.8.8", 403},
		{"user outside", staticPolicies{deny}, user, "8.8.8.8", 200},
		{"no app.access", staticPolicies{}, &jwtx.Claims{UserID: 4, Perms: []string{"post.create"}}, "8.8.8.8", 403},
		{"legacy token without perms", staticPolicies{}, &jwtx.Claims{UserID: 4}, "8.8.8.8", 200},
		{"not loaded: open", staticPolicies(nil), mod, "8.8.8.8", 200},
	} {
		if got := run(c.src, c.c, c.ip); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestStatusWriterUnwraps(t *testing.T) {
	var ok bool
	h := AccessLog(slog.New(slog.DiscardHandler))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ok = http.NewResponseController(w).SetWriteDeadline(time.Time{}) == nil
	}))
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !ok {
		t.Fatal("ResponseController cannot reach the connection through the access log writer")
	}
}

func TestEnvironment(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/posts", nil)
	r.RemoteAddr = "203.0.113.7:1234"
	r.Header.Set("Origin", "https://blog.example")
	tash, _ := time.LoadLocation("Asia/Tashkent")
	e := environment(r, false, tash, time.Date(2026, 10, 5, 20, 30, 0, 0, time.UTC)) // 20:30 UTC Monday is 01:30 Tuesday in Tashkent
	want := map[string]any{"ip": "203.0.113.7", "time": "01:30", "weekday": "tue", "date": "2026-10-06",
		"now": "2026-10-05T20:30:00Z", "method": "POST", "origin": "https://blog.example"}
	for k, v := range want {
		if e[k] != v {
			t.Errorf("env.%s = %v, want %v", k, e[k], v)
		}
	}
}

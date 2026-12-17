package transcoder

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestErrorHandlerMapsServiceErrors(t *testing.T) {
	cases := []struct {
		err        error
		wantStatus int
		wantCode   string
	}{
		{status.Error(codes.NotFound, "post.not_found: post not found"), 404, "post.not_found"},
		{status.Error(codes.AlreadyExists, "user.username_taken: username is taken"), 409, "user.username_taken"},
		{status.Error(codes.Unavailable, "connection refused"), 503, "upstream_unavailable"},
		{status.Error(codes.Internal, "pq: secret detail"), 500, "internal"},
		{status.Error(codes.InvalidArgument, "type mismatch, parameter: id, error: bad"), 400, "invalidargument"},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		errorHandler(context.Background(), nil, nil, w, nil, c.err)
		var body map[string]string
		_ = json.NewDecoder(w.Body).Decode(&body)
		if w.Code != c.wantStatus || body["code"] != c.wantCode {
			t.Errorf("%v: got %d %q, want %d %q", c.err, w.Code, body["code"], c.wantStatus, c.wantCode)
		}
		if c.wantStatus == 500 && body["message"] != "internal error" {
			t.Errorf("internal detail leaked: %q", body["message"])
		}
	}
}

func TestRoutingErrors(t *testing.T) {
	for in, want := range map[int]string{404: "not_found", 405: "method_not_allowed", 400: "bad_request"} {
		w := httptest.NewRecorder()
		routingErrorHandler(context.Background(), nil, nil, w, nil, in)
		var body map[string]string
		_ = json.NewDecoder(w.Body).Decode(&body)
		if w.Code != in || body["code"] != want {
			t.Errorf("%d: got %d %q", in, w.Code, body["code"])
		}
	}
}

func TestBlockInternal(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	h := blockInternal(ok)
	for path, want := range map[string]int{
		"/v1/posts:refs":  404,
		"/v1/users:batch": 404,
		"/v1/publications/1/members/2:can-publish": 404,
		"/v1/posts/1": 200,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
}

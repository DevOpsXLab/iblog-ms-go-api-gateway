package compat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	notificationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/notification/v1"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/application/session"
)

// Notification is the monolith's shape. Notification-service folds repeated
// activity into one row; actor is the latest actor.
type Notification struct {
	ID        int64      `json:"id"`
	UserID    int64      `json:"user_id"`
	Type      string     `json:"type"`
	ActorID   int64      `json:"actor_id"`
	Actor     string     `json:"actor"`
	PostID    int64      `json:"post_id"`
	CommentID int64      `json:"comment_id"`
	Count     int32      `json:"count"`
	Excerpt   string     `json:"excerpt,omitempty"`
	ReadAt    *time.Time `json:"read_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

var kindNames = map[notificationv1.Kind]string{
	notificationv1.Kind_KIND_FOLLOW:       "follow",
	notificationv1.Kind_KIND_LIKE:         "like",
	notificationv1.Kind_KIND_CLAP:         "clap",
	notificationv1.Kind_KIND_COMMENT:      "comment",
	notificationv1.Kind_KIND_COMMENT_LIKE: "comment_like",
	notificationv1.Kind_KIND_NEW_POST:     "new_post",
	notificationv1.Kind_KIND_MENTION:      "mention",
}

func kindFromName(s string) notificationv1.Kind {
	for k, v := range kindNames {
		if v == s {
			return k
		}
	}
	return notificationv1.Kind_KIND_UNSPECIFIED
}

func (h *Handler) notificationViews(r *http.Request, uid int64, ns []*notificationv1.Notification) ([]Notification, error) {
	ids := make([]int64, 0, len(ns))
	for _, n := range ns {
		ids = append(ids, n.GetActorId())
	}
	names, err := h.users(rpc(r), ids)
	if err != nil {
		return nil, err
	}
	out := make([]Notification, 0, len(ns))
	for _, n := range ns {
		v := Notification{ID: n.GetId(), UserID: uid, Type: kindNames[n.GetKind()], ActorID: n.GetActorId(),
			Actor: names[n.GetActorId()].GetUsername(), PostID: n.GetPostId(), CommentID: n.GetCommentId(),
			Count: n.GetCount(), Excerpt: n.GetExcerpt(), CreatedAt: ts(n.GetUpdatedAt())}
		if n.GetRead() {
			at := v.CreatedAt
			v.ReadAt = &at
		}
		out = append(out, v)
	}
	return out, nil
}

func (h *Handler) Notifications(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	ctx := rpc(r)
	limit, cursor := paging(r)
	res, err := h.C.Notification.ListNotifications(ctx, &notificationv1.ListNotificationsRequest{Limit: limit, Cursor: cursor,
		UnreadOnly: r.URL.Query().Get("unread") == "true"})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	unread, err := h.C.Notification.UnreadCount(ctx, &notificationv1.UnreadCountRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ns, err := h.notificationViews(r, uid, res.GetNotifications())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	m := pageMeta(int(limit), len(ns), res.GetNextCursor())
	writeJSON(w, http.StatusOK, envelope{Data: ns, Meta: struct {
		Meta
		Unread int64 `json:"unread"`
	}{m, unread.GetCount()}})
}

func (h *Handler) ReadNotifications(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		IDs []int64 `json:"ids"`
		All bool    `json:"all"`
	}
	if !decode(w, r, &in) {
		return
	}
	// Notification-service reads empty ids as "all"; the monolith needed
	// all=true for that and did nothing otherwise.
	if len(in.IDs) == 0 && !in.All {
		noContent(w)
		return
	}
	ids := in.IDs
	if in.All {
		ids = nil
	}
	if _, err := h.C.Notification.MarkRead(rpc(r), &notificationv1.MarkReadRequest{Ids: ids}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// unsubscribeLink is the one-click link from an email footer
// (?s=user&a=kind&sig=). No sign-in.
func (h *Handler) UnsubscribeLink(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	uid, err := strconv.ParseInt(q.Get("s"), 10, 64)
	kind := kindFromName(q.Get("a"))
	if err != nil || kind == notificationv1.Kind_KIND_UNSPECIFIED {
		problem(w, r, http.StatusBadRequest, "bad_request", "bad unsubscribe link")
		return
	}
	if _, err := h.C.Notification.UnsubscribeByLink(rpc(r), &notificationv1.UnsubscribeByLinkRequest{UserId: uid, Kind: kind, Signature: q.Get("sig")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// Streams. EventSource cannot send headers, so the browser trades its token
// for a single-use ticket first. The ticket keeps the token so the stream
// can call the services as that user; the stream ends when the token does
// and the client reconnects with a new ticket.

const (
	keepAlive = 25 * time.Second
	pollEvery = 5 * time.Second
)

func (h *Handler) StreamTicket(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	t, err := h.Sessions.IssueTicket(r.Context(), bearer(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusCreated, map[string]any{"ticket": t, "expires_in": int(session.TicketTTL.Seconds())})
}

// sse prepares a response for server-sent events.
func sse(w http.ResponseWriter) (*http.ResponseController, bool) {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	return rc, rc.Flush() == nil
}

func send(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(w, "data: {\"data\":%s}\n\n", b) // same envelope as JSON responses
}

// notificationStream pushes notifications that are new or updated since the
// stream opened, polling notification-service.
func (h *Handler) NotificationStream(w http.ResponseWriter, r *http.Request) {
	token, found, err := h.Sessions.RedeemTicket(r.Context(), r.URL.Query().Get("ticket"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !found {
		problem(w, r, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	uid := subject(token)
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	rc, ok := sse(w)
	if !ok {
		return
	}
	since := h.now()
	poll, ping := time.NewTicker(pollEvery), time.NewTicker(keepAlive)
	defer poll.Stop()
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case <-poll.C:
			res, err := h.C.Notification.ListNotifications(rpc(r), &notificationv1.ListNotificationsRequest{Limit: 20})
			if err != nil {
				return // token expired or service gone: the client reconnects
			}
			var fresh []*notificationv1.Notification
			for _, n := range res.GetNotifications() {
				if ts(n.GetUpdatedAt()).After(since) {
					fresh = append(fresh, n)
				}
			}
			if len(fresh) == 0 {
				continue
			}
			since = ts(fresh[0].GetUpdatedAt())
			ns, err := h.notificationViews(r, uid, fresh)
			if err != nil {
				return
			}
			for i := len(ns) - 1; i >= 0; i-- { // oldest first
				send(w, ns[i])
			}
		}
		if rc.Flush() != nil {
			return
		}
	}
}

// commentStream pushes comments added to a post since the stream opened.
// Public, like the post's comments.
func (h *Handler) CommentStream(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	// Start after the newest comment so only new ones are sent.
	cursor := ""
	for {
		res, err := h.C.Engagement.ListComments(rpc(r), &engagementv1.ListCommentsRequest{PostId: id, Limit: 100, Cursor: cursor})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if cs := res.GetComments(); len(cs) > 0 {
			cursor = strconv.FormatInt(cs[len(cs)-1].GetId(), 10)
		}
		if res.GetNextCursor() == "" {
			break
		}
	}
	rc, ok := sse(w)
	if !ok {
		return
	}
	poll, ping := time.NewTicker(pollEvery), time.NewTicker(keepAlive)
	defer poll.Stop()
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		case <-poll.C:
			res, err := h.C.Engagement.ListComments(rpc(r), &engagementv1.ListCommentsRequest{PostId: id, Limit: 100, Cursor: cursor})
			if err != nil {
				return
			}
			cs, err := h.comments(r, res.GetComments())
			if err != nil {
				return
			}
			for _, c := range cs {
				send(w, c)
				cursor = strconv.FormatInt(c.ID, 10)
			}
		}
		if rc.Flush() != nil {
			return
		}
	}
}

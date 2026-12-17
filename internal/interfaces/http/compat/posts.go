package compat

import (
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	analyticsv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/analytics/v1"
	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
)

// listing writes one page of service posts.
func (h *Handler) listing(w http.ResponseWriter, r *http.Request, q *contentv1.ListPostsRequest) {
	res, err := h.C.Content.ListPosts(rpc(r), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ps, err := h.posts(r, res.GetPosts(), false)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, ps, pageMeta(int(q.GetLimit()), len(ps), res.GetNextCursor()))
}

func listQuery(r *http.Request) *contentv1.ListPostsRequest {
	limit, cursor := paging(r)
	q := r.URL.Query()
	return &contentv1.ListPostsRequest{
		Limit: min(limit, 50), Cursor: cursor, Query: strings.TrimSpace(q.Get("q")), Tag: q.Get("tag"),
		CategoryId: qInt(r, "category"), LabelId: qInt(r, "label"),
	}
}

func (h *Handler) ListPosts(w http.ResponseWriter, r *http.Request) { h.listing(w, r, listQuery(r)) }

func (h *Handler) CategoryPosts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	q := listQuery(r)
	q.CategoryId = id
	h.listing(w, r, q)
}

func (h *Handler) UserPosts(w http.ResponseWriter, r *http.Request) {
	uid, err := h.userID(r, r.PathValue("username"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := listQuery(r)
	q.AuthorId = uid
	h.listing(w, r, q)
}

// myPosts lists the caller's posts, drafts included; ?status= narrows.
func (h *Handler) MyPosts(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	q := listQuery(r)
	q.AuthorId, q.Drafts = uid, true
	if s := r.URL.Query().Get("status"); s != "" {
		q.Status = statusFromName(s)
	}
	h.listing(w, r, q)
}

func (h *Handler) AdminPosts(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	q := listQuery(r)
	q.Status = statusFromName(r.URL.Query().Get("status"))
	if q.Status == contentv1.PostStatus_POST_STATUS_UNSPECIFIED {
		q.Status = contentv1.PostStatus_POST_STATUS_PUBLISHED
	}
	h.listing(w, r, q)
}

// one loads a post and answers with it in full.
func (h *Handler) one(w http.ResponseWriter, r *http.Request, q *contentv1.GetPostRequest, code int) {
	res, err := h.C.Content.GetPost(rpc(r), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePost(w, r, res.GetPost(), code)
}

func (h *Handler) writePost(w http.ResponseWriter, r *http.Request, p *contentv1.Post, code int) {
	ps, err := h.posts(r, []*contentv1.Post{p}, true)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, code, ps[0])
}

func byID(id int64) *contentv1.GetPostRequest {
	return &contentv1.GetPostRequest{By: &contentv1.GetPostRequest_Id{Id: id}}
}

func (h *Handler) GetPost(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r, "id"); ok {
		h.one(w, r, byID(id), http.StatusOK)
	}
}

func (h *Handler) GetPostBySlug(w http.ResponseWriter, r *http.Request) {
	h.one(w, r, &contentv1.GetPostRequest{By: &contentv1.GetPostRequest_Slug{Slug: r.PathValue("slug")}}, http.StatusOK)
}

// Draft is the monolith's create/update body. Absent fields keep their
// current value on update.
type Draft struct {
	Title         *string    `json:"title"`
	Subtitle      *string    `json:"subtitle"`
	Status        *string    `json:"status"`
	PublishAt     *time.Time `json:"publish_at"`
	Body          *string    `json:"body"`
	CategoryID    *int64     `json:"category_id"`
	PublicationID *int64     `json:"publication_id"`
	CoverURL      *string    `json:"cover_url"`
	CanonicalURL  *string    `json:"canonical_url"`
	Tags          *[]string  `json:"tags"`
	LabelIDs      *[]int64   `json:"label_ids"`
}

func val[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func (h *Handler) CreatePost(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var d Draft
	if !decode(w, r, &d) {
		return
	}
	ctx := rpc(r)
	res, err := h.C.Content.CreatePost(ctx, &contentv1.CreatePostRequest{
		Title: val(d.Title), Subtitle: val(d.Subtitle), Body: val(d.Body), CoverUrl: val(d.CoverURL),
		CanonicalUrl: val(d.CanonicalURL), CategoryId: val(d.CategoryID), Tags: val(d.Tags), PublicationId: val(d.PublicationID),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p, err := h.settle(r, res.GetPost(), d, "published")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePost(w, r, p, http.StatusCreated)
}

// updatePost is the monolith's PUT: the body is the whole draft, merged
// over the current post.
func (h *Handler) UpdatePost(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var d Draft
	if !decode(w, r, &d) {
		return
	}
	ctx := rpc(r)
	cur, err := h.C.Content.GetPost(ctx, byID(id))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	up := &contentv1.UpdatePostRequest{
		Id: id, Version: cur.GetPost().GetVersion(), Title: d.Title, Subtitle: d.Subtitle, Body: d.Body,
		CoverUrl: d.CoverURL, CanonicalUrl: d.CanonicalURL, CategoryId: d.CategoryID, PublicationId: d.PublicationID,
	}
	if d.Tags != nil {
		up.Tags, up.ReplaceTags = *d.Tags, true
	}
	res, err := h.C.Content.UpdatePost(ctx, up)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p, err := h.settle(r, res.GetPost(), d, statusNames[cur.GetPost().GetStatus()])
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePost(w, r, p, http.StatusOK)
}

// settle applies a draft's labels and status after its text is saved.
// def is the status when the draft names none.
func (h *Handler) settle(r *http.Request, p *contentv1.Post, d Draft, def string) (*contentv1.Post, error) {
	ctx := rpc(r)
	if d.LabelIDs != nil {
		if _, err := h.C.Content.SetPostLabels(ctx, &contentv1.SetPostLabelsRequest{PostId: p.GetId(), LabelIds: *d.LabelIDs}); err != nil {
			return nil, err
		}
	}
	want := def
	if d.Status != nil && *d.Status != "" {
		want = *d.Status
	}
	if want == statusNames[p.GetStatus()] && want != "scheduled" {
		return h.reload(r, p.GetId())
	}
	var err error
	switch want {
	case "published", "unlisted":
		_, err = h.C.Content.PublishPost(ctx, &contentv1.PublishPostRequest{Id: p.GetId(), Unlisted: want == "unlisted"})
	case "scheduled":
		if d.PublishAt == nil {
			return nil, badRequest("publish_at is required for a scheduled post")
		}
		_, err = h.C.Content.SchedulePost(ctx, &contentv1.SchedulePostRequest{Id: p.GetId(), PublishAt: timestamppb.New(*d.PublishAt)})
	case "draft":
		_, err = h.C.Content.UnpublishPost(ctx, &contentv1.UnpublishPostRequest{Id: p.GetId()})
	default:
		return nil, badRequest("status must be draft, scheduled, published or unlisted")
	}
	if err != nil {
		return nil, err
	}
	return h.reload(r, p.GetId())
}

func (h *Handler) reload(r *http.Request, id int64) (*contentv1.Post, error) {
	res, err := h.C.Content.GetPost(rpc(r), byID(id))
	return res.GetPost(), err
}

func (h *Handler) DeletePost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Content.DeletePost(rpc(r), &contentv1.DeletePostRequest{Id: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// visitor identifies an anonymous reader for view counting.
func (h *Handler) visitor(r *http.Request) string {
	if uid := h.viewer(r); uid != 0 {
		return "user:" + strconv.FormatInt(uid, 10)
	}
	ip := r.Header.Get("X-Real-Ip")
	if ip == "" {
		ip, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	return "ip:" + ip
}

func (h *Handler) ViewPost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if h.C.Analytics == nil {
		noContent(w)
		return
	}
	_, err := h.C.Analytics.TrackView(rpc(r), &analyticsv1.TrackViewRequest{PostId: id, SessionId: h.visitor(r), Referrer: r.Referer()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// readCountsAfter is when a read counts (the monolith's rule of thumb).
const readCountsAfter = 30

func (h *Handler) ReadPost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Progress float64 `json:"progress"`
		Seconds  int32   `json:"seconds"`
	}
	if !decode(w, r, &in) {
		return
	}
	counted := in.Seconds >= readCountsAfter || in.Progress >= 0.8
	if h.C.Analytics != nil && counted {
		if _, err := h.C.Analytics.TrackRead(rpc(r), &analyticsv1.TrackReadRequest{PostId: id, SessionId: h.visitor(r), Seconds: in.Seconds}); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	data(w, http.StatusOK, map[string]bool{"counted": counted})
}

func (h *Handler) Trending(w http.ResponseWriter, r *http.Request) {
	days, limit := int32(qInt(r, "days")), int32(qInt(r, "limit"))
	if days <= 0 {
		days = 7
	}
	if limit <= 0 {
		limit = 10
	}
	res, err := h.C.Analytics.Trending(rpc(r), &analyticsv1.TrendingRequest{Days: days, Limit: limit})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ids, views := make([]int64, 0, len(res.GetPosts())), map[int64]int64{}
	for _, t := range res.GetPosts() {
		ids = append(ids, t.GetPostId())
		views[t.GetPostId()] = t.GetViews()
	}
	ps, err := h.postsByID(r, ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	for i := range ps {
		ps[i].Views = views[ps[i].ID]
	}
	data(w, http.StatusOK, ps)
}

func (h *Handler) RelatedPosts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	limit := int32(qInt(r, "limit"))
	if limit <= 0 {
		limit = 5
	}
	res, err := h.C.Content.RelatedPosts(rpc(r), &contentv1.RelatedPostsRequest{Id: id, Limit: limit})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ps, err := h.posts(r, res.GetPosts(), false)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, ps)
}

// Reactions answer with the whole post, as the monolith did.

func (h *Handler) react(w http.ResponseWriter, r *http.Request, do func(id int64) error) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	if err := do(id); err != nil {
		h.fail(w, r, err)
		return
	}
	h.one(w, r, byID(id), http.StatusOK)
}

func (h *Handler) LikePost(w http.ResponseWriter, r *http.Request) {
	h.react(w, r, func(id int64) error {
		_, err := h.C.Engagement.Like(rpc(r), &engagementv1.LikeRequest{PostId: id})
		return err
	})
}

func (h *Handler) UnlikePost(w http.ResponseWriter, r *http.Request) {
	h.react(w, r, func(id int64) error {
		_, err := h.C.Engagement.Unlike(rpc(r), &engagementv1.UnlikeRequest{PostId: id})
		return err
	})
}

func (h *Handler) ClapPost(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Count int32 `json:"count"`
	}
	if !decode(w, r, &in) {
		return
	}
	h.react(w, r, func(id int64) error {
		_, err := h.C.Engagement.Clap(rpc(r), &engagementv1.ClapRequest{PostId: id, Count: max(in.Count, 1)})
		if status.Code(err) == codes.AlreadyExists {
			return nil // the monolith capped claps silently
		}
		return err
	})
}

func (h *Handler) Bookmark(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Engagement.Bookmark(rpc(r), &engagementv1.BookmarkRequest{PostId: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) Unbookmark(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Engagement.Unbookmark(rpc(r), &engagementv1.UnbookmarkRequest{PostId: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) MyBookmarks(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	limit, cursor := paging(r)
	res, err := h.C.Engagement.ListBookmarks(rpc(r), &engagementv1.ListBookmarksRequest{Limit: min(limit, 50), Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ps, err := h.postsByID(r, res.GetPostIds())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, ps, pageMeta(int(limit), len(ps), res.GetNextCursor()))
}

// Highlights.

type Highlight struct {
	ID        int64     `json:"id"`
	PostID    int64     `json:"post_id"`
	UserID    int64     `json:"user_id"`
	Text      string    `json:"text"`
	Start     int32     `json:"start"`
	End       int32     `json:"end"`
	CreatedAt time.Time `json:"created_at"`
}

type TopHighlight struct {
	Text  string `json:"text"`
	Start int32  `json:"start"`
	End   int32  `json:"end"`
	Count int64  `json:"count"`
}

func highlightView(x *engagementv1.Highlight) Highlight {
	return Highlight{ID: x.GetId(), PostID: x.GetPostId(), UserID: x.GetUserId(), Text: x.GetText(),
		Start: x.GetStart(), End: x.GetEnd(), CreatedAt: ts(x.GetCreatedAt())}
}

func (h *Handler) ListHighlights(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	res, err := h.C.Engagement.ListHighlights(rpc(r), &engagementv1.ListHighlightsRequest{PostId: id})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := struct {
		Top  []TopHighlight `json:"top"`
		Mine []Highlight    `json:"mine"`
	}{[]TopHighlight{}, []Highlight{}}
	for _, t := range res.GetTop() {
		out.Top = append(out.Top, TopHighlight{Text: t.GetText(), Start: t.GetStart(), End: t.GetEnd(), Count: t.GetReaders()})
	}
	for _, m := range res.GetMine() {
		out.Mine = append(out.Mine, highlightView(m))
	}
	data(w, http.StatusOK, out)
}

func (h *Handler) AddHighlight(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Start int32 `json:"start"`
		End   int32 `json:"end"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Engagement.AddHighlight(rpc(r), &engagementv1.AddHighlightRequest{PostId: id, Start: in.Start, End: in.End})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusCreated, highlightView(res.GetHighlight()))
}

func (h *Handler) DeleteHighlight(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Engagement.DeleteHighlight(rpc(r), &engagementv1.DeleteHighlightRequest{Id: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// Revisions.

type Revision struct {
	ID             int64     `json:"id"`
	PostID         int64     `json:"post_id"`
	Version        int64     `json:"version"`
	Title          string    `json:"title"`
	Subtitle       string    `json:"subtitle"`
	Body           string    `json:"body,omitempty"`
	EditorID       int64     `json:"editor_id"`
	Editor         string    `json:"editor"`
	CreatedAt      time.Time `json:"created_at"`
	contentVersion int64     // content-service's number for it
}

func (h *Handler) revisions(r *http.Request, postID int64) ([]Revision, error) {
	ctx := rpc(r)
	res, err := h.C.Content.ListRevisions(ctx, &contentv1.ListRevisionsRequest{PostId: postID})
	if err != nil {
		return nil, err
	}
	editors := make([]int64, 0, len(res.GetRevisions()))
	for _, v := range res.GetRevisions() {
		editors = append(editors, v.GetEditorId())
	}
	names, err := h.users(ctx, editors)
	if err != nil {
		return nil, err
	}
	// The monolith numbered a post's revisions 1, 2, 3...; content numbers
	// them by the post's version. Clients see the monolith's numbers.
	versions := make([]int64, 0, len(res.GetRevisions()))
	for _, v := range res.GetRevisions() {
		versions = append(versions, v.GetVersion())
	}
	slices.Sort(versions)
	out := make([]Revision, 0, len(res.GetRevisions()))
	for _, v := range res.GetRevisions() {
		n := int64(slices.Index(versions, v.GetVersion()) + 1)
		out = append(out, Revision{ID: n, PostID: postID, Version: n, Title: v.GetTitle(), Subtitle: v.GetSubtitle(),
			Body: v.GetBody(), EditorID: v.GetEditorId(), Editor: names[v.GetEditorId()].GetUsername(), CreatedAt: ts(v.GetCreatedAt()),
			contentVersion: v.GetVersion()})
	}
	return out, nil
}

func (h *Handler) ListRevisions(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	vs, err := h.revisions(r, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	for i := range vs {
		vs[i].Body = "" // lists carry no bodies
	}
	data(w, http.StatusOK, vs)
}

func (h *Handler) GetRevision(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	version, ok := pathID(w, r, "version")
	if !ok {
		return
	}
	vs, err := h.revisions(r, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	cur, err := h.C.Content.GetPost(rpc(r), byID(id))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	for _, v := range vs {
		if v.Version == version {
			p := cur.GetPost()
			data(w, http.StatusOK, struct {
				Revision
				Diff Diff `json:"diff"`
			}{v, compare(v.Title, v.Subtitle, v.Body, p.GetTitle(), p.GetSubtitle(), p.GetBody())})
			return
		}
	}
	h.fail(w, r, notFound("revision"))
}

func (h *Handler) RestoreRevision(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	version, ok := pathID(w, r, "version")
	if !ok {
		return
	}
	vs, err := h.revisions(r, id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(vs, func(v Revision) bool { return v.Version == version })
	if i < 0 {
		h.fail(w, r, notFound("revision"))
		return
	}
	res, err := h.C.Content.RestoreRevision(rpc(r), &contentv1.RestoreRevisionRequest{PostId: id, Version: vs[i].contentVersion})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePost(w, r, res.GetPost(), http.StatusOK)
}

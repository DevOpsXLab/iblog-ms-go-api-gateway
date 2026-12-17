package compat

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"time"

	analyticsv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/analytics/v1"

	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/common/v1"
	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
)

// The monolith's JSON shapes. Field names and omitempty follow it exactly;
// clients validate them.

type User struct {
	ID            int64      `json:"id"`
	Username      string     `json:"username"`
	Email         string     `json:"email,omitempty"`
	EmailVerified bool       `json:"email_verified"`
	DisplayName   string     `json:"display_name"`
	Bio           string     `json:"bio"`
	AvatarURL     string     `json:"avatar_url"`
	Roles         []string   `json:"roles"`
	DeletedAt     *time.Time `json:"deleted_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type Summary struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
}

type Label struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type Post struct {
	ID            int64      `json:"id"`
	Title         string     `json:"title"`
	Subtitle      string     `json:"subtitle"`
	Slug          string     `json:"slug"`
	Status        string     `json:"status"`
	Body          string     `json:"body"`
	BodyHTML      string     `json:"body_html,omitempty"`
	ReadingTime   int32      `json:"reading_time"`
	PublishAt     *time.Time `json:"publish_at,omitempty"`
	PublishedAt   *time.Time `json:"published_at"`
	Author        string     `json:"author"`
	CategoryID    int64      `json:"category_id"`
	PublicationID int64      `json:"publication_id"`
	UserID        int64      `json:"user_id"`
	CoverURL      string     `json:"cover_url"`
	CanonicalURL  string     `json:"canonical_url"`
	Tags          []string   `json:"tags"`
	Labels        []Label    `json:"labels"`
	Likes         int64      `json:"likes"`
	Claps         int64      `json:"claps"`
	CommentsCount int64      `json:"comments_count"`
	Views         int64      `json:"views"`
	Liked         bool       `json:"liked"`
	MyClaps       int32      `json:"my_claps"`
	Bookmarked    bool       `json:"bookmarked"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func ts(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

func tsp(t *timestamppb.Timestamp) *time.Time {
	if t == nil {
		return nil
	}
	v := t.AsTime()
	return &v
}

func userView(u *identityv1.User) User {
	roles := u.GetRoles()
	if roles == nil {
		roles = []string{}
	}
	return User{
		ID: u.GetId(), Username: u.GetUsername(), Email: u.GetEmail(), EmailVerified: u.GetEmailVerified(),
		DisplayName: u.GetDisplayName(), Bio: u.GetBio(), AvatarURL: u.GetAvatarUrl(), Roles: roles,
		DeletedAt: tsp(u.GetDeletedAt()), CreatedAt: ts(u.GetCreatedAt()),
	}
}

func summaryView(u *commonv1.UserRef) Summary {
	return Summary{ID: u.GetId(), Username: u.GetUsername(), DisplayName: u.GetDisplayName(), AvatarURL: u.GetAvatarUrl()}
}

var statusNames = map[contentv1.PostStatus]string{
	contentv1.PostStatus_POST_STATUS_DRAFT:     "draft",
	contentv1.PostStatus_POST_STATUS_SCHEDULED: "scheduled",
	contentv1.PostStatus_POST_STATUS_PUBLISHED: "published",
	contentv1.PostStatus_POST_STATUS_UNLISTED:  "unlisted",
}

func statusFromName(s string) contentv1.PostStatus {
	for k, v := range statusNames {
		if v == s {
			return k
		}
	}
	return contentv1.PostStatus_POST_STATUS_UNSPECIFIED
}

// users loads summaries for ids (deduplicated). Missing users are absent.
func (h *Handler) users(ctx context.Context, ids []int64) (map[int64]*commonv1.UserRef, error) {
	out := map[int64]*commonv1.UserRef{}
	ids = uniq(ids)
	if len(ids) == 0 {
		return out, nil
	}
	for chunk := range slices.Chunk(ids, 100) {
		res, err := h.C.Identity.GetUsers(h.internal(ctx), &identityv1.GetUsersRequest{Ids: chunk})
		if err != nil {
			return nil, err
		}
		for _, u := range res.GetUsers() {
			out[u.GetId()] = u
		}
	}
	return out, nil
}

func uniq(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	seen := map[int64]bool{}
	for _, id := range ids {
		if id != 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// userID resolves a username in a path to an id.
func (h *Handler) userID(r *http.Request, username string) (int64, error) {
	res, err := h.C.Identity.GetUser(rpc(r), &identityv1.GetUserRequest{By: &identityv1.GetUserRequest_Username{Username: username}})
	if err != nil {
		return 0, err
	}
	return res.GetUser().GetId(), nil
}

// posts turns service posts into monolith posts: author names, counters,
// the viewer's own reactions and labels. single adds rendered HTML.
func (h *Handler) posts(r *http.Request, ps []*contentv1.Post, single bool) ([]Post, error) {
	ctx := rpc(r)
	out := make([]Post, 0, len(ps))
	if len(ps) == 0 {
		return out, nil
	}
	ids, authors := make([]int64, len(ps)), make([]int64, len(ps))
	for i, p := range ps {
		ids[i], authors[i] = p.GetId(), p.GetAuthorId()
	}
	names, err := h.users(ctx, authors)
	if err != nil {
		return nil, err
	}
	stats := map[int64]*engagementv1.PostStats{}
	if h.C.Engagement != nil {
		res, err := h.C.Engagement.GetStats(ctx, &engagementv1.GetStatsRequest{PostIds: ids})
		if err != nil {
			return nil, err
		}
		for _, s := range res.GetStats() {
			stats[s.GetPostId()] = s
		}
	}
	labels, err := h.labels(ctx)
	if err != nil {
		return nil, err
	}
	views := h.views(ctx, ids)
	for _, p := range ps {
		v := postView(p)
		v.Author = names[p.GetAuthorId()].GetUsername()
		for _, id := range p.GetLabelIds() {
			if l, ok := labels[id]; ok {
				v.Labels = append(v.Labels, l)
			}
		}
		if s := stats[p.GetId()]; s != nil {
			v.Likes, v.Claps, v.CommentsCount = s.GetLikes(), s.GetClaps(), s.GetComments()
			v.Liked, v.MyClaps, v.Bookmarked = s.GetLiked(), s.GetMyClaps(), s.GetBookmarked()
		}
		v.Views = views[p.GetId()]
		if single {
			v.BodyHTML = renderMarkdown(p.GetBody())
		}
		out = append(out, v)
	}
	return out, nil
}

func postView(p *contentv1.Post) Post {
	tags := p.GetTags()
	if tags == nil {
		tags = []string{}
	}
	return Post{
		ID: p.GetId(), Title: p.GetTitle(), Subtitle: p.GetSubtitle(), Slug: p.GetSlug(), Status: statusNames[p.GetStatus()],
		Body: p.GetBody(), ReadingTime: max(1, p.GetReadingMinutes()), PublishAt: tsp(p.GetPublishAt()), PublishedAt: tsp(p.GetPublishedAt()),
		CategoryID: p.GetCategoryId(), PublicationID: p.GetPublicationId(), UserID: p.GetAuthorId(),
		CoverURL: p.GetCoverUrl(), CanonicalURL: p.GetCanonicalUrl(), Tags: tags, Labels: []Label{},
		CreatedAt: ts(p.GetCreatedAt()), UpdatedAt: ts(p.GetUpdatedAt()),
	}
}

func (h *Handler) labels(ctx context.Context) (map[int64]Label, error) {
	res, err := h.C.Content.ListLabels(ctx, &contentv1.ListLabelsRequest{})
	if err != nil {
		return nil, err
	}
	out := map[int64]Label{}
	for _, l := range res.GetLabels() {
		out[l.GetId()] = Label{ID: l.GetId(), Name: l.GetName(), Color: l.GetColor()}
	}
	return out, nil
}

// postsByID loads posts in the given order (feeds, bookmarks, lists).
func (h *Handler) postsByID(r *http.Request, ids []int64) ([]Post, error) {
	ids = uniq(ids)
	if len(ids) == 0 {
		return []Post{}, nil
	}
	res, err := h.C.Content.ListPosts(rpc(r), &contentv1.ListPostsRequest{Ids: ids, Limit: int32(len(ids))})
	if err != nil {
		return nil, err
	}
	byID := map[int64]*contentv1.Post{}
	for _, p := range res.GetPosts() {
		byID[p.GetId()] = p
	}
	ordered := make([]*contentv1.Post, 0, len(ids))
	for _, id := range ids {
		if p, ok := byID[id]; ok {
			ordered = append(ordered, p)
		}
	}
	return h.posts(r, ordered, false)
}

// views is best effort: counters are decoration, so an analytics outage
// shows 0 instead of failing the page.
func (h *Handler) views(ctx context.Context, ids []int64) map[int64]int64 {
	out := map[int64]int64{}
	if h.C.Analytics == nil {
		return out
	}
	for i := 0; i < len(ids); i += 100 {
		res, err := h.C.Analytics.GetPostViews(ctx, &analyticsv1.GetPostViewsRequest{PostIds: ids[i:min(i+100, len(ids))]})
		if err != nil {
			h.Log.WarnContext(ctx, "post views unavailable", "err", err)
			return out
		}
		maps.Copy(out, res.GetViews())
	}
	return out
}

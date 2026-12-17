package compat

import (
	"net/http"
	"strconv"
	"time"

	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
	socialv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/social/v1"
)

// Profile is a public profile with the viewer's relation to it.
type Profile struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"display_name"`
	Bio          string    `json:"bio"`
	AvatarURL    string    `json:"avatar_url"`
	CreatedAt    time.Time `json:"created_at"`
	Posts        int       `json:"posts"`
	Likes        int       `json:"likes"`
	Followers    int64     `json:"followers"`
	Following    int64     `json:"following"`
	IsFollowing  bool      `json:"is_following"`
	IsSubscribed bool      `json:"is_subscribed"`
	PinnedPostID int64     `json:"pinned_post_id"`
}

// profilePostsCap bounds how far compat pages to count a user's posts.
const profilePostsCap = 200

func (h *Handler) Profile(w http.ResponseWriter, r *http.Request) {
	ctx := rpc(r)
	res, err := h.C.Identity.GetUser(ctx, &identityv1.GetUserRequest{By: &identityv1.GetUserRequest_Username{Username: r.PathValue("username")}})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u := res.GetUser()
	if u.GetDeletedAt() != nil {
		h.fail(w, r, notFound("user"))
		return
	}
	p := Profile{ID: u.GetId(), Username: u.GetUsername(), DisplayName: u.GetDisplayName(), Bio: u.GetBio(),
		AvatarURL: u.GetAvatarUrl(), CreatedAt: ts(u.GetCreatedAt()), PinnedPostID: u.GetPinnedPostId()}
	if rel, err := h.C.Social.GetRelationship(ctx, &socialv1.GetRelationshipRequest{TargetId: u.GetId()}); err == nil {
		x := rel.GetRelationship()
		p.Followers, p.Following = x.GetFollowers(), x.GetFollowingCount()
		p.IsFollowing, p.IsSubscribed = x.GetFollowing(), x.GetSubscribed()
	} else {
		h.fail(w, r, err)
		return
	}
	cursor := ""
	var ids []int64
	for p.Posts < profilePostsCap {
		ps, err := h.C.Content.ListPosts(ctx, &contentv1.ListPostsRequest{AuthorId: u.GetId(), Limit: 50, Cursor: cursor})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		p.Posts += len(ps.GetPosts())
		for _, x := range ps.GetPosts() {
			ids = append(ids, x.GetId())
		}
		if cursor = ps.GetNextCursor(); cursor == "" {
			break
		}
	}
	// Likes received across the counted posts.
	if h.C.Engagement != nil && len(ids) > 0 {
		for i := 0; i < len(ids); i += 100 {
			res, err := h.C.Engagement.GetStats(ctx, &engagementv1.GetStatsRequest{PostIds: ids[i:min(i+100, len(ids))]})
			if err != nil {
				h.fail(w, r, err)
				return
			}
			for _, s := range res.GetStats() {
				p.Likes += int(s.GetLikes())
			}
		}
	}
	data(w, http.StatusOK, p)
}

// people writes a page of user summaries.
func (h *Handler) people(w http.ResponseWriter, r *http.Request, ids []int64, limit int32, next string) {
	names, err := h.users(rpc(r), ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]Summary, 0, len(ids))
	for _, id := range ids {
		if u, ok := names[id]; ok {
			out = append(out, summaryView(u))
		}
	}
	page(w, out, pageMeta(int(limit), len(out), next))
}

func (h *Handler) Followers(w http.ResponseWriter, r *http.Request)   { h.follows(w, r, true) }
func (h *Handler) FollowingOf(w http.ResponseWriter, r *http.Request) { h.follows(w, r, false) }

func (h *Handler) follows(w http.ResponseWriter, r *http.Request, followers bool) {
	uid, err := h.userID(r, r.PathValue("username"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	limit, cursor := paging(r)
	var ids []int64
	var next string
	if followers {
		res, e := h.C.Social.ListFollowers(rpc(r), &socialv1.ListFollowersRequest{UserId: uid, Limit: limit, Cursor: cursor})
		ids, next, err = res.GetUserIds(), res.GetNextCursor(), e
	} else {
		res, e := h.C.Social.ListFollowing(rpc(r), &socialv1.ListFollowingRequest{UserId: uid, Limit: limit, Cursor: cursor})
		ids, next, err = res.GetUserIds(), res.GetNextCursor(), e
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.people(w, r, ids, limit, next)
}

// toward runs a relation change against the user named in the path.
func (h *Handler) toward(w http.ResponseWriter, r *http.Request, do func(target int64) error) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	target, err := h.userID(r, r.PathValue("username"))
	if err == nil {
		err = do(target)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) Follow(w http.ResponseWriter, r *http.Request) {
	h.toward(w, r, func(t int64) error {
		_, err := h.C.Social.Follow(rpc(r), &socialv1.FollowRequest{TargetId: t})
		return err
	})
}

func (h *Handler) Unfollow(w http.ResponseWriter, r *http.Request) {
	h.toward(w, r, func(t int64) error {
		_, err := h.C.Social.Unfollow(rpc(r), &socialv1.UnfollowRequest{TargetId: t})
		return err
	})
}

func (h *Handler) Subscribe(w http.ResponseWriter, r *http.Request) {
	h.toward(w, r, func(t int64) error {
		_, err := h.C.Social.Subscribe(rpc(r), &socialv1.SubscribeRequest{AuthorId: t})
		return err
	})
}

func (h *Handler) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	h.toward(w, r, func(t int64) error {
		_, err := h.C.Social.Unsubscribe(rpc(r), &socialv1.UnsubscribeRequest{AuthorId: t})
		return err
	})
}

func (h *Handler) Relate(kind socialv1.RelationKind, set bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.toward(w, r, func(t int64) error {
			var err error
			if set {
				_, err = h.C.Social.SetRelation(rpc(r), &socialv1.SetRelationRequest{TargetId: t, Kind: kind})
			} else {
				_, err = h.C.Social.ClearRelation(rpc(r), &socialv1.ClearRelationRequest{TargetId: t, Kind: kind})
			}
			return err
		})
	}
}

func (h *Handler) Related(kind socialv1.RelationKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := h.requireUser(w, r); !ok {
			return
		}
		limit, cursor := paging(r)
		res, err := h.C.Social.ListRelations(rpc(r), &socialv1.ListRelationsRequest{Kind: kind, Limit: limit, Cursor: cursor})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		h.people(w, r, res.GetUserIds(), limit, res.GetNextCursor())
	}
}

// Feeds.

func (h *Handler) feedPage(w http.ResponseWriter, r *http.Request, items []*socialv1.FeedItem, limit int32, next string) {
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.GetPostId())
	}
	ps, err := h.postsByID(r, ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, ps, pageMeta(int(limit), len(ps), next))
}

func (h *Handler) Feed(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	limit, cursor := paging(r)
	res, err := h.C.Social.Feed(rpc(r), &socialv1.FeedRequest{Limit: min(limit, 50), Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.feedPage(w, r, res.GetItems(), limit, res.GetNextCursor())
}

func (h *Handler) ForYou(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	limit, cursor := paging(r)
	res, err := h.C.Social.ForYou(rpc(r), &socialv1.ForYouRequest{Limit: min(limit, 50), Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.feedPage(w, r, res.GetItems(), limit, res.GetNextCursor())
}

// Hiding. The monolith hid posts, authors and tags; hiding an author is a
// mute here.

type Hide struct {
	Kind      string    `json:"kind"`
	Target    string    `json:"target"`
	CreatedAt time.Time `json:"created_at"`
}

func (h *Handler) Hidden(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	ctx := rpc(r)
	res, err := h.C.Social.ListHidden(ctx, &socialv1.ListHiddenRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := []Hide{}
	for _, id := range res.GetPostIds() {
		out = append(out, Hide{Kind: "post", Target: strconv.FormatInt(id, 10)})
	}
	for _, t := range res.GetTags() {
		out = append(out, Hide{Kind: "tag", Target: t})
	}
	mutes, err := h.C.Social.ListRelations(ctx, &socialv1.ListRelationsRequest{Kind: socialv1.RelationKind_RELATION_KIND_MUTE, Limit: 100})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	names, err := h.users(ctx, mutes.GetUserIds())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	for _, id := range mutes.GetUserIds() {
		if u, ok := names[id]; ok {
			out = append(out, Hide{Kind: "author", Target: u.GetUsername()})
		}
	}
	page(w, out, pageMeta(len(out), len(out), ""))
}

func (h *Handler) Hide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}
	if !decode(w, r, &in) {
		return
	}
	h.setHidden(w, r, in.Kind, in.Target, true)
}

func (h *Handler) Unhide(w http.ResponseWriter, r *http.Request) {
	h.setHidden(w, r, r.PathValue("kind"), r.PathValue("target"), false)
}

func (h *Handler) setHidden(w http.ResponseWriter, r *http.Request, kind, target string, on bool) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	ctx := rpc(r)
	var err error
	switch kind {
	case "post":
		id, perr := strconv.ParseInt(target, 10, 64)
		if perr != nil {
			err = badRequest("target must be a post id")
		} else if on {
			_, err = h.C.Social.HidePost(ctx, &socialv1.HidePostRequest{PostId: id})
		} else {
			_, err = h.C.Social.UnhidePost(ctx, &socialv1.UnhidePostRequest{PostId: id})
		}
	case "tag":
		if on {
			_, err = h.C.Social.HideTag(ctx, &socialv1.HideTagRequest{Tag: target})
		} else {
			_, err = h.C.Social.UnhideTag(ctx, &socialv1.UnhideTagRequest{Tag: target})
		}
	case "author":
		var uid int64
		if uid, err = h.userID(r, target); err == nil {
			if on {
				_, err = h.C.Social.SetRelation(ctx, &socialv1.SetRelationRequest{TargetId: uid, Kind: socialv1.RelationKind_RELATION_KIND_MUTE})
			} else {
				_, err = h.C.Social.ClearRelation(ctx, &socialv1.ClearRelationRequest{TargetId: uid, Kind: socialv1.RelationKind_RELATION_KIND_MUTE})
			}
		}
	default:
		err = badRequest("kind must be post, author or tag")
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) Pin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PostID int64 `json:"post_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.PostID <= 0 {
		problem(w, r, http.StatusBadRequest, "bad_request", "post_id required")
		return
	}
	h.setPin(w, r, in.PostID)
}

func (h *Handler) Unpin(w http.ResponseWriter, r *http.Request) { h.setPin(w, r, 0) }

func (h *Handler) setPin(w http.ResponseWriter, r *http.Request, postID int64) {
	uid, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if postID != 0 {
		p, err := h.C.Content.GetPost(rpc(r), byID(postID))
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if p.GetPost().GetAuthorId() != uid {
			h.fail(w, r, notFound("post"))
			return
		}
	}
	if _, err := h.C.Identity.UpdateProfile(rpc(r), &identityv1.UpdateProfileRequest{PinnedPostId: &postID}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

type SuggestedUser struct {
	Summary
	Followers     int64  `json:"followers"`
	MutualFollows int64  `json:"mutual_follows"`
	Reason        string `json:"reason"`
}

func (h *Handler) SuggestedUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	limit := int32(qInt(r, "limit"))
	if limit <= 0 {
		limit = 10
	}
	ctx := rpc(r)
	res, err := h.C.Social.SuggestUsers(ctx, &socialv1.SuggestUsersRequest{Limit: limit})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ids := make([]int64, 0, len(res.GetUsers()))
	for _, s := range res.GetUsers() {
		ids = append(ids, s.GetUserId())
	}
	names, err := h.users(ctx, ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := []SuggestedUser{}
	for _, s := range res.GetUsers() {
		u, ok := names[s.GetUserId()]
		if !ok {
			continue
		}
		reason := "popular"
		switch {
		case s.GetMutual() > 0:
			reason = "followed_by_people_you_follow"
		case s.GetTagPosts() > 0:
			reason = "writes_about_your_tags"
		}
		out = append(out, SuggestedUser{Summary: summaryView(u), Followers: s.GetFollowers(), MutualFollows: s.GetMutual(), Reason: reason})
	}
	data(w, http.StatusOK, out)
}

package compat

import (
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	socialv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/social/v1"
)

// Comments.

type Comment struct {
	ID        int64      `json:"id"`
	PostID    int64      `json:"post_id"`
	ParentID  int64      `json:"parent_id"`
	UserID    int64      `json:"user_id"`
	Author    string     `json:"author"`
	Text      string     `json:"text"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at,omitempty"`
	Likes     int64      `json:"likes"`
	Liked     bool       `json:"liked"`
}

func (h *Handler) comments(r *http.Request, cs []*engagementv1.Comment) ([]Comment, error) {
	ids := make([]int64, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.GetAuthorId())
	}
	names, err := h.users(rpc(r), ids)
	if err != nil {
		return nil, err
	}
	out := make([]Comment, 0, len(cs))
	for _, c := range cs {
		out = append(out, Comment{ID: c.GetId(), PostID: c.GetPostId(), ParentID: c.GetParentId(), UserID: c.GetAuthorId(),
			Author: names[c.GetAuthorId()].GetUsername(), Text: c.GetBody(), CreatedAt: ts(c.GetCreatedAt()),
			EditedAt: tsp(c.GetEditedAt()), Likes: c.GetLikes()})
	}
	return out, nil
}

func (h *Handler) oneComment(w http.ResponseWriter, r *http.Request, c *engagementv1.Comment, code int) {
	cs, err := h.comments(r, []*engagementv1.Comment{c})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, code, cs[0])
}

func (h *Handler) ListComments(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	limit, cursor := paging(r)
	res, err := h.C.Engagement.ListComments(rpc(r), &engagementv1.ListCommentsRequest{PostId: id, Limit: limit, Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	cs, err := h.comments(r, res.GetComments())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, cs, pageMeta(int(limit), len(cs), res.GetNextCursor()))
}

func (h *Handler) AdminComments(w http.ResponseWriter, r *http.Request) {
	limit, cursor := paging(r)
	res, err := h.C.Engagement.ListAllComments(rpc(r), &engagementv1.ListAllCommentsRequest{Limit: limit, Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	cs, err := h.comments(r, res.GetComments())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, cs, pageMeta(int(limit), len(cs), res.GetNextCursor()))
}

func (h *Handler) AddComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Text     string `json:"text"`
		ParentID int64  `json:"parent_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Engagement.AddComment(rpc(r), &engagementv1.AddCommentRequest{PostId: id, ParentId: in.ParentID, Body: in.Text})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.oneComment(w, r, res.GetComment(), http.StatusCreated)
}

func (h *Handler) EditComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Engagement.EditComment(rpc(r), &engagementv1.EditCommentRequest{Id: id, Body: in.Text})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.oneComment(w, r, res.GetComment(), http.StatusOK)
}

func (h *Handler) DeleteComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Engagement.DeleteComment(rpc(r), &engagementv1.DeleteCommentRequest{Id: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) LikeComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	res, err := h.C.Engagement.LikeComment(rpc(r), &engagementv1.LikeCommentRequest{Id: id})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.oneComment(w, r, res.GetComment(), http.StatusOK)
}

func (h *Handler) UnlikeComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	res, err := h.C.Engagement.UnlikeComment(rpc(r), &engagementv1.UnlikeCommentRequest{Id: id})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.oneComment(w, r, res.GetComment(), http.StatusOK)
}

// Reading lists. Engagement keys lists by id; the monolith by slug. Compat
// slugs are "<name>-<id>", so the id is always the last part.

type List struct {
	ID          int64     `json:"id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Private     bool      `json:"private"`
	UserID      int64     `json:"user_id"`
	Owner       string    `json:"owner"`
	Posts       int       `json:"posts"`
	Contains    *bool     `json:"contains,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(name string, id int64) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if s == "" {
		return strconv.FormatInt(id, 10)
	}
	return s + "-" + strconv.FormatInt(id, 10)
}

func slugID(slug string) (int64, error) {
	id, err := strconv.ParseInt(slug[strings.LastIndex(slug, "-")+1:], 10, 64)
	if err != nil || id <= 0 {
		return 0, notFound("list")
	}
	return id, nil
}

func (h *Handler) lists(r *http.Request, ls []*engagementv1.ReadingList, postID int64) ([]List, error) {
	owners := make([]int64, 0, len(ls))
	for _, l := range ls {
		owners = append(owners, l.GetOwnerId())
	}
	names, err := h.users(rpc(r), owners)
	if err != nil {
		return nil, err
	}
	out := make([]List, 0, len(ls))
	for _, l := range ls {
		v := List{ID: l.GetId(), Slug: slugify(l.GetName(), l.GetId()), Name: l.GetName(), Private: !l.GetPublic(),
			UserID: l.GetOwnerId(), Owner: names[l.GetOwnerId()].GetUsername(), Posts: len(l.GetPostIds())}
		if postID != 0 {
			has := false
			for _, p := range l.GetPostIds() {
				has = has || p == postID
			}
			v.Contains = &has
		}
		out = append(out, v)
	}
	return out, nil
}

func (h *Handler) writeList(w http.ResponseWriter, r *http.Request, l *engagementv1.ReadingList, code int) {
	ls, err := h.lists(r, []*engagementv1.ReadingList{l}, 0)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, code, ls[0])
}

type listInput struct {
	Name        *string `json:"name"`
	Description string  `json:"description"`
	Private     *bool   `json:"private"`
}

func (h *Handler) CreateList(w http.ResponseWriter, r *http.Request) {
	var in listInput
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Engagement.CreateList(rpc(r), &engagementv1.CreateListRequest{Name: val(in.Name), Public: !val(in.Private)})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeList(w, r, res.GetList(), http.StatusCreated)
}

func (h *Handler) GetList(w http.ResponseWriter, r *http.Request) {
	id, err := slugID(r.PathValue("slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Engagement.GetList(rpc(r), &engagementv1.GetListRequest{Id: id})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeList(w, r, res.GetList(), http.StatusOK)
}

func (h *Handler) UpdateList(w http.ResponseWriter, r *http.Request) {
	id, err := slugID(r.PathValue("slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var in listInput
	if !decode(w, r, &in) {
		return
	}
	req := &engagementv1.UpdateListRequest{Id: id, Name: in.Name}
	if in.Private != nil {
		pub := !*in.Private
		req.Public = &pub
	}
	res, err := h.C.Engagement.UpdateList(rpc(r), req)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeList(w, r, res.GetList(), http.StatusOK)
}

func (h *Handler) DeleteList(w http.ResponseWriter, r *http.Request) {
	id, err := slugID(r.PathValue("slug"))
	if err == nil {
		_, err = h.C.Engagement.DeleteList(rpc(r), &engagementv1.DeleteListRequest{Id: id})
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) ListPostsOf(w http.ResponseWriter, r *http.Request) {
	id, err := slugID(r.PathValue("slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Engagement.GetList(rpc(r), &engagementv1.GetListRequest{Id: id})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	limit, cursor := paging(r)
	ids := res.GetList().GetPostIds()
	start, _ := strconv.Atoi(cursor)
	start = min(max(start, 0), len(ids))
	end := min(start+int(min(limit, 50)), len(ids))
	ps, err := h.postsByID(r, ids[start:end])
	if err != nil {
		h.fail(w, r, err)
		return
	}
	next := ""
	if end < len(ids) {
		next = strconv.Itoa(end)
	}
	m := pageMeta(int(limit), len(ids), next)
	page(w, ps, m)
}

func (h *Handler) AddToList(w http.ResponseWriter, r *http.Request) {
	h.listItem(w, r, true)
}

func (h *Handler) RemoveFromList(w http.ResponseWriter, r *http.Request) {
	h.listItem(w, r, false)
}

func (h *Handler) listItem(w http.ResponseWriter, r *http.Request, add bool) {
	id, err := slugID(r.PathValue("slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	postID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if add {
		_, err = h.C.Engagement.AddToList(rpc(r), &engagementv1.AddToListRequest{ListId: id, PostId: postID})
	} else {
		_, err = h.C.Engagement.RemoveFromList(rpc(r), &engagementv1.RemoveFromListRequest{ListId: id, PostId: postID})
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) MyLists(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	res, err := h.C.Engagement.ListMyLists(rpc(r), &engagementv1.ListMyListsRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ls, err := h.lists(r, res.GetLists(), qInt(r, "post_id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, ls, pageMeta(len(ls), len(ls), ""))
}

func (h *Handler) UserLists(w http.ResponseWriter, r *http.Request) {
	uid, err := h.userID(r, r.PathValue("username"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Engagement.ListUserLists(rpc(r), &engagementv1.ListUserListsRequest{UserId: uid})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ls, err := h.lists(r, res.GetLists(), 0)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, ls, pageMeta(len(ls), len(ls), ""))
}

// Series.

type Series struct {
	ID          int64     `json:"id"`
	Slug        string    `json:"slug"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	UserID      int64     `json:"user_id"`
	Author      string    `json:"author"`
	Parts       int32     `json:"parts"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Part struct {
	Position    int32      `json:"position"`
	PostID      int64      `json:"post_id"`
	Title       string     `json:"title"`
	Slug        string     `json:"slug"`
	Status      string     `json:"status"`
	PublishedAt *time.Time `json:"published_at"`
}

func (h *Handler) seriesViews(r *http.Request, ss []*contentv1.Series) ([]Series, error) {
	ids := make([]int64, 0, len(ss))
	for _, s := range ss {
		ids = append(ids, s.GetAuthorId())
	}
	names, err := h.users(rpc(r), ids)
	if err != nil {
		return nil, err
	}
	out := make([]Series, 0, len(ss))
	for _, s := range ss {
		out = append(out, Series{ID: s.GetId(), Slug: s.GetSlug(), Title: s.GetTitle(), Description: s.GetDescription(),
			UserID: s.GetAuthorId(), Author: names[s.GetAuthorId()].GetUsername(), Parts: s.GetParts(),
			CreatedAt: ts(s.GetCreatedAt()), UpdatedAt: ts(s.GetUpdatedAt())})
	}
	return out, nil
}

func partView(p *contentv1.SeriesPart) *Part {
	if p == nil {
		return nil
	}
	return &Part{Position: p.GetPosition(), PostID: p.GetPostId(), Title: p.GetTitle(), Slug: p.GetSlug(),
		Status: statusNames[p.GetStatus()], PublishedAt: tsp(p.GetPublishedAt())}
}

func parts(ps []*contentv1.SeriesPart) []Part {
	out := make([]Part, 0, len(ps))
	for _, p := range ps {
		out = append(out, *partView(p))
	}
	return out
}

func (h *Handler) writeSeries(w http.ResponseWriter, r *http.Request, s *contentv1.Series, ps []*contentv1.SeriesPart, code int) {
	vs, err := h.seriesViews(r, []*contentv1.Series{s})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if ps == nil {
		data(w, code, vs[0])
		return
	}
	data(w, code, struct {
		Series
		Posts []Part `json:"posts"`
	}{vs[0], parts(ps)})
}

func (h *Handler) seriesBySlug(r *http.Request) (*contentv1.GetSeriesResponse, error) {
	return h.C.Content.GetSeries(rpc(r), &contentv1.GetSeriesRequest{By: &contentv1.GetSeriesRequest_Slug{Slug: r.PathValue("slug")}})
}

func (h *Handler) CreateSeries(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Content.CreateSeries(rpc(r), &contentv1.CreateSeriesRequest{Title: in.Title, Description: in.Description})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeSeries(w, r, res.GetSeries(), nil, http.StatusCreated)
}

func (h *Handler) GetSeries(w http.ResponseWriter, r *http.Request) {
	res, err := h.seriesBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeSeries(w, r, res.GetSeries(), res.GetParts(), http.StatusOK)
}

func (h *Handler) UpdateSeries(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       *string `json:"title"`
		Description *string `json:"description"`
	}
	if !decode(w, r, &in) {
		return
	}
	cur, err := h.seriesBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Content.UpdateSeries(rpc(r), &contentv1.UpdateSeriesRequest{Id: cur.GetSeries().GetId(),
		Title: in.Title, Description: in.Description, Version: cur.GetSeries().GetVersion()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeSeries(w, r, res.GetSeries(), nil, http.StatusOK)
}

func (h *Handler) DeleteSeries(w http.ResponseWriter, r *http.Request) {
	cur, err := h.seriesBySlug(r)
	if err == nil {
		_, err = h.C.Content.DeleteSeries(rpc(r), &contentv1.DeleteSeriesRequest{Id: cur.GetSeries().GetId()})
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) SetSeriesPosts(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PostIDs []int64 `json:"post_ids"`
	}
	if !decode(w, r, &in) {
		return
	}
	cur, err := h.seriesBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Content.SetSeriesPosts(rpc(r), &contentv1.SetSeriesPostsRequest{Id: cur.GetSeries().GetId(),
		PostIds: in.PostIDs, Version: cur.GetSeries().GetVersion()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeSeries(w, r, res.GetSeries(), res.GetParts(), http.StatusOK)
}

func (h *Handler) UserSeries(w http.ResponseWriter, r *http.Request) {
	uid, err := h.userID(r, r.PathValue("username"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Content.ListSeries(rpc(r), &contentv1.ListSeriesRequest{AuthorId: uid})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	vs, err := h.seriesViews(r, res.GetSeries())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, vs)
}

func (h *Handler) PostSeries(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	res, err := h.C.Content.GetPostSeries(rpc(r), &contentv1.GetPostSeriesRequest{PostId: id})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	vs, err := h.seriesViews(r, []*contentv1.Series{res.GetSeries()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, struct {
		Series   Series `json:"series"`
		Position int32  `json:"position"`
		Prev     *Part  `json:"prev"`
		Next     *Part  `json:"next"`
		Posts    []Part `json:"posts"`
	}{vs[0], res.GetPosition(), partView(res.GetPrev()), partView(res.GetNext()), parts(res.GetParts())})
}

// Categories, labels and tags.

type Category struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (h *Handler) ListCategories(w http.ResponseWriter, r *http.Request) {
	res, err := h.C.Content.ListCategories(rpc(r), &contentv1.ListCategoriesRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]Category, 0, len(res.GetCategories()))
	for _, c := range res.GetCategories() {
		out = append(out, Category{ID: c.GetId(), Name: c.GetName()})
	}
	data(w, http.StatusOK, out)
}

func (h *Handler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Content.CreateCategory(rpc(r), &contentv1.CreateCategoryRequest{Name: in.Name})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusCreated, Category{ID: res.GetCategory().GetId(), Name: res.GetCategory().GetName()})
}

func (h *Handler) DeleteCategory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Content.DeleteCategory(rpc(r), &contentv1.DeleteCategoryRequest{Id: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) ListLabels(w http.ResponseWriter, r *http.Request) {
	ls, err := h.labels(rpc(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]Label, 0, len(ls))
	for _, l := range ls {
		out = append(out, l)
	}
	slicesSortLabels(out)
	data(w, http.StatusOK, out)
}

func (h *Handler) CreateLabel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Content.CreateLabel(rpc(r), &contentv1.CreateLabelRequest{Name: in.Name, Color: in.Color})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	l := res.GetLabel()
	data(w, http.StatusCreated, Label{ID: l.GetId(), Name: l.GetName(), Color: l.GetColor()})
}

func (h *Handler) DeleteLabel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Content.DeleteLabel(rpc(r), &contentv1.DeleteLabelRequest{Id: id}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

type TagCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

func (h *Handler) ListTags(w http.ResponseWriter, r *http.Request) {
	res, err := h.C.Content.ListTags(rpc(r), &contentv1.ListTagsRequest{Limit: 100})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]TagCount, 0, len(res.GetTags()))
	for _, t := range res.GetTags() {
		out = append(out, TagCount{Name: t.GetTag(), Count: t.GetPosts()})
	}
	data(w, http.StatusOK, out)
}

func (h *Handler) FollowTag(w http.ResponseWriter, r *http.Request) {
	if _, err := h.C.Social.FollowTag(rpc(r), &socialv1.FollowTagRequest{Tag: r.PathValue("tag")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) UnfollowTag(w http.ResponseWriter, r *http.Request) {
	if _, err := h.C.Social.UnfollowTag(rpc(r), &socialv1.UnfollowTagRequest{Tag: r.PathValue("tag")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) MyTags(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	res, err := h.C.Social.ListFollowedTags(rpc(r), &socialv1.ListFollowedTagsRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	tags := res.GetTags()
	if tags == nil {
		tags = []string{}
	}
	data(w, http.StatusOK, tags)
}

func slicesSortLabels(ls []Label) {
	slices.SortFunc(ls, func(a, b Label) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
}

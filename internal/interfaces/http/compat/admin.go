package compat

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	analyticsv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/analytics/v1"
	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/engagement/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
	moderationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/moderation/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Reports.

type Report struct {
	ID         int64      `json:"id"`
	ReporterID int64      `json:"reporter_id"`
	Reporter   string     `json:"reporter"`
	TargetType string     `json:"target_type"`
	TargetID   int64      `json:"target_id"`
	Reason     string     `json:"reason"`
	Note       string     `json:"note"`
	Status     string     `json:"status"`
	ResolvedBy int64      `json:"resolved_by"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	Reports    int        `json:"reports"`
}

var targetNames = map[moderationv1.TargetType]string{
	moderationv1.TargetType_TARGET_TYPE_POST:    "post",
	moderationv1.TargetType_TARGET_TYPE_COMMENT: "comment",
	moderationv1.TargetType_TARGET_TYPE_USER:    "user",
}

// The monolith's report statuses: resolved meant action was taken.
var reportStatusNames = map[moderationv1.ReportStatus]string{
	moderationv1.ReportStatus_REPORT_STATUS_OPEN:      "open",
	moderationv1.ReportStatus_REPORT_STATUS_ACTIONED:  "resolved",
	moderationv1.ReportStatus_REPORT_STATUS_DISMISSED: "dismissed",
}

// The monolith's reasons mapped onto moderation's.
var reasonMap = map[string]string{"abuse": "harassment", "off_topic": "other"}

func (h *Handler) reports(r *http.Request, rs []*moderationv1.Report) ([]Report, error) {
	ids := make([]int64, 0, len(rs))
	for _, x := range rs {
		ids = append(ids, x.GetReporterId())
	}
	names, err := h.users(rpc(r), ids)
	if err != nil {
		return nil, err
	}
	out := make([]Report, 0, len(rs))
	for _, x := range rs {
		out = append(out, Report{ID: x.GetId(), ReporterID: x.GetReporterId(), Reporter: names[x.GetReporterId()].GetUsername(),
			TargetType: targetNames[x.GetTargetType()], TargetID: x.GetTargetId(), Reason: x.GetReason(), Note: x.GetNote(),
			Status: reportStatusNames[x.GetStatus()], ResolvedBy: x.GetResolvedBy(), ResolvedAt: tsp(x.GetResolvedAt()),
			CreatedAt: ts(x.GetCreatedAt()), Reports: 1})
	}
	return out, nil
}

func (h *Handler) CreateReport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TargetType string `json:"target_type"`
		TargetID   int64  `json:"target_id"`
		Reason     string `json:"reason"`
		Note       string `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	tt := moderationv1.TargetType_TARGET_TYPE_UNSPECIFIED
	for k, v := range targetNames {
		if v == in.TargetType {
			tt = k
		}
	}
	reason := in.Reason
	if m, ok := reasonMap[reason]; ok {
		reason = m
		if in.Note == "" {
			in.Note = in.Reason
		}
	}
	req := &moderationv1.FileReportRequest{TargetType: tt, TargetId: in.TargetID, Reason: reason, Note: in.Note}
	res, err := h.C.Moderation.FileReport(rpc(r), req)
	// moderation learns about posts and comments from events, a moment after
	// they are written; a report on something just created may beat them.
	for wait := 200 * time.Millisecond; err != nil && wait <= 1600*time.Millisecond && strings.HasPrefix(status.Convert(err).Message(), "report.target_not_found"); wait *= 2 {
		select {
		case <-r.Context().Done():
		case <-time.After(wait):
		}
		res, err = h.C.Moderation.FileReport(rpc(r), req)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rs, err := h.reports(r, []*moderationv1.Report{res.GetReport()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusCreated, rs[0])
}

func (h *Handler) AdminReports(w http.ResponseWriter, r *http.Request) {
	limit, cursor := paging(r)
	st := moderationv1.ReportStatus_REPORT_STATUS_OPEN
	for k, v := range reportStatusNames {
		if v == r.URL.Query().Get("status") {
			st = k
		}
	}
	res, err := h.C.Moderation.ListReports(rpc(r), &moderationv1.ListReportsRequest{Status: st, Limit: limit, Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	rs, err := h.reports(r, res.GetReports())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, rs, pageMeta(int(limit), len(rs), res.GetNextCursor()))
}

// removeReported deletes the reported post or comment now, as the monolith
// did, so the moderator sees it gone. ReportResolved does the same through
// Kafka (and wins if this fails); deleting twice is harmless.
func (h *Handler) removeReported(r *http.Request, rep *moderationv1.Report) {
	var err error
	switch rep.GetTargetType() {
	case moderationv1.TargetType_TARGET_TYPE_POST:
		_, err = h.C.Content.DeletePost(rpc(r), &contentv1.DeletePostRequest{Id: rep.GetTargetId()})
	case moderationv1.TargetType_TARGET_TYPE_COMMENT:
		if h.C.Engagement != nil {
			_, err = h.C.Engagement.DeleteComment(rpc(r), &engagementv1.DeleteCommentRequest{Id: rep.GetTargetId()})
		}
	}
	if err != nil && status.Code(err) != codes.NotFound {
		h.Log.WarnContext(r.Context(), "remove reported content now; the event will retry", "report", rep.GetId(), "err", err)
	}
}

func (h *Handler) DecideReport(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Status        string `json:"status"`
		RemoveContent bool   `json:"remove_content"`
	}
	if !decode(w, r, &in) {
		return
	}
	actioned := in.Status == "resolved"
	if !actioned && in.Status != "dismissed" {
		problem(w, r, http.StatusBadRequest, "bad_request", "status must be resolved or dismissed")
		return
	}
	res, err := h.C.Moderation.ResolveReport(rpc(r), &moderationv1.ResolveReportRequest{ReportId: id, Actioned: actioned, Remove: actioned && in.RemoveContent})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if actioned && in.RemoveContent {
		h.removeReported(r, res.GetReport())
	}
	rs, err := h.reports(r, []*moderationv1.Report{res.GetReport()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, rs[0])
}

// Bans.

type Sanction struct {
	UserID    int64      `json:"user_id"`
	Username  string     `json:"username"`
	Kind      string     `json:"kind"`
	Reason    string     `json:"reason"`
	Until     *time.Time `json:"until,omitempty"`
	ActorID   int64      `json:"actor_id"`
	CreatedAt time.Time  `json:"created_at"`
}

func (h *Handler) sanctions(r *http.Request, ss []*moderationv1.Sanction) ([]Sanction, error) {
	ids := make([]int64, 0, len(ss))
	for _, s := range ss {
		ids = append(ids, s.GetUserId())
	}
	names, err := h.users(rpc(r), ids)
	if err != nil {
		return nil, err
	}
	out := make([]Sanction, 0, len(ss))
	for _, s := range ss {
		kind := "banned"
		if s.GetUntil() != nil {
			kind = "suspended"
		}
		out = append(out, Sanction{UserID: s.GetUserId(), Username: names[s.GetUserId()].GetUsername(), Kind: kind,
			Reason: s.GetReason(), Until: tsp(s.GetUntil()), ActorID: s.GetActorId(), CreatedAt: ts(s.GetCreatedAt())})
	}
	return out, nil
}

func (h *Handler) ListBans(w http.ResponseWriter, r *http.Request) {
	limit, cursor := paging(r)
	res, err := h.C.Moderation.ListSanctions(rpc(r), &moderationv1.ListSanctionsRequest{Limit: limit, Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ss, err := h.sanctions(r, res.GetSanctions())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page(w, ss, pageMeta(int(limit), len(ss), res.GetNextCursor()))
}

func (h *Handler) GetBan(w http.ResponseWriter, r *http.Request) {
	uid, err := h.userID(r, r.PathValue("username"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Moderation.GetSanction(rpc(r), &moderationv1.GetSanctionRequest{UserId: uid})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if res.GetSanction() == nil {
		problem(w, r, http.StatusNotFound, "sanction.not_found", "no ban")
		return
	}
	ss, err := h.sanctions(r, []*moderationv1.Sanction{res.GetSanction()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, ss[0])
}

func (h *Handler) BanUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string     `json:"reason"`
		Until  *time.Time `json:"until"`
	}
	if !decode(w, r, &in) {
		return
	}
	uid, err := h.userID(r, r.PathValue("username"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	days := int32(0) // permanent
	if in.Until != nil {
		days = int32(max(1, math.Ceil(time.Until(*in.Until).Hours()/24)))
	}
	res, err := h.C.Moderation.SanctionUser(rpc(r), &moderationv1.SanctionUserRequest{UserId: uid, Reason: in.Reason, Days: days})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ss, err := h.sanctions(r, []*moderationv1.Sanction{res.GetSanction()})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, ss[0])
}

func (h *Handler) UnbanUser(w http.ResponseWriter, r *http.Request) {
	uid, err := h.userID(r, r.PathValue("username"))
	if err == nil {
		_, err = h.C.Moderation.LiftSanction(rpc(r), &moderationv1.LiftSanctionRequest{UserId: uid})
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// Users and stats.

func (h *Handler) AdminUsers(w http.ResponseWriter, r *http.Request) {
	limit, cursor := paging(r)
	res, err := h.C.Identity.ListUsers(rpc(r), &identityv1.ListUsersRequest{Query: r.URL.Query().Get("q"), Limit: limit, Cursor: cursor})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]User, 0, len(res.GetUsers()))
	for _, u := range res.GetUsers() {
		out = append(out, userView(u))
	}
	page(w, out, pageMeta(int(limit), len(out), res.GetNextCursor()))
}

// AdminStats is the monolith's dashboard totals, from the analytics
// warehouse: users and posts count sign-ups and first publications it has
// seen (data imported from the monolith has no events, so it is not counted).
func (h *Handler) AdminStats(w http.ResponseWriter, r *http.Request) {
	ctx := rpc(r)
	site, err := h.C.Analytics.SiteTotals(ctx, &analyticsv1.SiteTotalsRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	cats, err := h.C.Content.ListCategories(ctx, &contentv1.ListCategoriesRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, map[string]int64{
		"posts": site.GetTotal().GetNewPosts(), "users": site.GetTotal().GetNewUsers(), "comments": site.GetTotal().GetComments(),
		"likes": site.GetTotal().GetLikes(), "categories": int64(len(cats.GetCategories())),
	})
}

// adminAnalytics: the monolith's product analytics (DAU, funnels) were not
// ported; it answered the same way when analytics was off.
func (h *Handler) AdminAnalytics(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	if h.C.Analytics == nil {
		problem(w, r, http.StatusNotFound, "not_found", "analytics disabled")
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	res, err := h.C.Analytics.ProductReport(rpc(r), &analyticsv1.ProductReportRequest{Days: int32(days)})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	type count struct {
		Day   string `json:"day,omitempty"`
		Key   string `json:"key,omitempty"`
		Step  string `json:"step,omitempty"`
		Count int64  `json:"count"`
	}
	dayList := func(ds []*analyticsv1.DayCount) []count {
		out := []count{}
		for _, d := range ds {
			out = append(out, count{Day: d.GetDay(), Count: d.GetCount()})
		}
		return out
	}
	keyList := func(ks []*analyticsv1.KeyCount) []count {
		out := []count{}
		for _, k := range ks {
			out = append(out, count{Key: k.GetKey(), Count: k.GetCount()})
		}
		return out
	}
	funnel := []count{}
	for _, f := range res.GetFunnel() {
		funnel = append(funnel, count{Step: f.GetStep(), Count: f.GetCount()})
	}
	ret := res.GetRetention()
	data(w, http.StatusOK, map[string]any{
		"days": res.GetDays(), "dau": dayList(res.GetDau()), "wau": res.GetWau(), "mau": res.GetMau(),
		"signups": dayList(res.GetSignups()), "avg_read_seconds": res.GetAvgReadSeconds(), "total_read_hours": res.GetTotalReadHours(),
		"funnel": funnel, "retention": map[string]any{"cohort": ret.GetCohort(), "d1": ret.GetD1(), "d7": ret.GetD7(), "d30": ret.GetD30()},
		"top_paths": keyList(res.GetTopPaths()), "languages": keyList(res.GetLanguages()),
	})
}

// Author stats.

type AuthorStat struct {
	PostID      int64      `json:"post_id"`
	Title       string     `json:"title"`
	Slug        string     `json:"slug"`
	Status      string     `json:"status"`
	PublishedAt *time.Time `json:"published_at"`
	Views       int64      `json:"views"`
	Likes       int64      `json:"likes"`
	Claps       int64      `json:"claps"`
	Comments    int64      `json:"comments"`
	Bookmarks   int64      `json:"bookmarks"`
	Highlights  int64      `json:"highlights"`
	Reads       int64      `json:"reads"`
	ReadRatio   float64    `json:"read_ratio"`
}

func (h *Handler) MyStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	ctx := rpc(r)
	res, err := h.C.Analytics.AuthorStats(ctx, &analyticsv1.AuthorStatsRequest{From: h.now().AddDate(0, 0, -365).Format(time.DateOnly)})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ids := make([]int64, 0, len(res.GetPosts()))
	for _, p := range res.GetPosts() {
		ids = append(ids, p.GetPostId())
	}
	ps, err := h.postsByID(r, ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	byID := map[int64]Post{}
	for _, p := range ps {
		byID[p.ID] = p
	}
	items := []AuthorStat{}
	var totals struct {
		Views    int64 `json:"views"`
		Claps    int64 `json:"claps"`
		Comments int64 `json:"comments"`
		Reads    int64 `json:"reads"`
	}
	for _, pt := range res.GetPosts() {
		t, p := pt.GetTotal(), byID[pt.GetPostId()]
		s := AuthorStat{PostID: pt.GetPostId(), Title: p.Title, Slug: p.Slug, Status: p.Status, PublishedAt: p.PublishedAt,
			Views: t.GetViews(), Likes: p.Likes, Claps: p.Claps, Comments: p.CommentsCount, Reads: t.GetReads()}
		if s.Views > 0 {
			s.ReadRatio = float64(s.Reads) / float64(s.Views)
		}
		totals.Views += s.Views
		totals.Claps += s.Claps
		totals.Comments += s.Comments
		totals.Reads += s.Reads
		items = append(items, s)
	}
	writeJSON(w, http.StatusOK, envelope{Data: items, Meta: struct {
		Meta
		Totals any `json:"totals"`
	}{pageMeta(len(items), len(items), ""), totals}})
}

func (h *Handler) PostDailyStats(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	days := qInt(r, "days")
	if days <= 0 {
		days = 30
	}
	from := h.now().AddDate(0, 0, -int(days)+1).Format(time.DateOnly)
	res, err := h.C.Analytics.PostStats(rpc(r), &analyticsv1.PostStatsRequest{PostId: id, From: from, To: h.now().Format(time.DateOnly)})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	type day struct {
		Date  string `json:"date"`
		Views int64  `json:"views"`
		Reads int64  `json:"reads"`
	}
	out := []day{}
	for _, d := range res.GetDays() {
		out = append(out, day{Date: d.GetDay(), Views: d.GetViews(), Reads: d.GetReads()})
	}
	data(w, http.StatusOK, struct {
		PostID int64 `json:"post_id"`
		Days   []day `json:"days"`
	}{id, out})
}

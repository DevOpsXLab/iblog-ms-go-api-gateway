// Package router is the gateway's whole HTTP surface in one place: every
// route, which handler serves it, and the middleware in front of them.
//
//	/healthz      liveness
//	/v1/...       REST to gRPC transcoder (routes come from the proto http
//	              annotations; see contracts/proto/iblog/*/v1)
//	/v1/uploads   media-service upload proxy
//	/api/...      monolith-compatible API for the existing clients (below)
package router

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/iBlog/iblog-ms-go-api-gateway/internal/infrastructure/jwtx"
	"github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/compat"
	mw "github.com/iBlog/iblog-ms-go-api-gateway/internal/interfaces/http/middleware"

	socialv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/social/v1"
)

// Deps is what the routes need.
type Deps struct {
	Log      *slog.Logger
	Redis    redis.UniversalClient
	Verifier *jwtx.Verifier

	V1     http.Handler // transcoder
	Media  http.Handler // media upload proxy, nil when not deployed
	Compat *compat.Handler

	// Policies feed the app.access gate; nil turns the gate off.
	Policies mw.PolicySource
	Location *time.Location

	CORSOrigins    []string
	RateLimit      int
	AuthRateLimit  int
	TrustProxy     bool
	RequestTimeout time.Duration
	UploadTimeout  time.Duration
}

// New returns the gateway's root handler.
func New(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	// /v1
	mux.Handle("/v1/", d.V1)
	if d.Media != nil {
		mux.Handle("/v1/uploads", d.Media)
		mux.Handle("/v1/uploads/", d.Media)
	}

	// /api
	h := d.Compat
	block, mute := socialv1.RelationKind_RELATION_KIND_BLOCK, socialv1.RelationKind_RELATION_KIND_MUTE

	// auth
	mux.HandleFunc("POST /api/auth/register", h.Register)
	mux.HandleFunc("POST /api/auth/login", h.Login)
	mux.HandleFunc("POST /api/auth/login/2fa", h.LoginMFA)
	mux.HandleFunc("POST /api/auth/refresh", h.Refresh)
	mux.HandleFunc("POST /api/auth/logout", h.Logout)
	mux.HandleFunc("POST /api/auth/logout-all", h.LogoutAll)
	mux.HandleFunc("POST /api/auth/forgot-password", h.ForgotPassword)
	mux.HandleFunc("POST /api/auth/reset-password", h.ResetPassword)
	mux.HandleFunc("POST /api/auth/verify-email", h.VerifyEmail)

	// me: account
	mux.HandleFunc("GET /api/me", h.Me)
	mux.HandleFunc("PATCH /api/me", h.UpdateMe)
	mux.HandleFunc("DELETE /api/me", h.DeleteMe)
	mux.HandleFunc("PUT /api/me/password", h.ChangePassword)
	mux.HandleFunc("POST /api/me/verify-email", h.ResendVerification)
	mux.HandleFunc("GET /api/me/sessions", h.MySessions)
	mux.HandleFunc("DELETE /api/me/sessions/{id}", h.RevokeSession)
	mux.HandleFunc("GET /api/me/2fa", h.MfaStatus)
	mux.HandleFunc("POST /api/me/2fa/setup", h.MfaSetup)
	mux.HandleFunc("POST /api/me/2fa/enable", h.MfaEnable)
	mux.HandleFunc("POST /api/me/2fa/disable", h.MfaDisable)
	mux.HandleFunc("POST /api/me/2fa/backup-codes", h.MfaBackupCodes)

	// me: content and reading
	mux.HandleFunc("GET /api/me/posts", h.MyPosts)
	mux.HandleFunc("GET /api/me/feed", h.Feed)
	mux.HandleFunc("GET /api/me/for-you", h.ForYou)
	mux.HandleFunc("GET /api/me/stats", h.MyStats)
	mux.HandleFunc("GET /api/me/stats/{id}", h.PostDailyStats)
	mux.HandleFunc("GET /api/me/hidden", h.Hidden)
	mux.HandleFunc("POST /api/me/hidden", h.Hide)
	mux.HandleFunc("DELETE /api/me/hidden/{kind}/{target}", h.Unhide)
	mux.HandleFunc("PUT /api/me/pin", h.Pin)
	mux.HandleFunc("DELETE /api/me/pin", h.Unpin)
	mux.HandleFunc("GET /api/me/bookmarks", h.MyBookmarks)
	mux.HandleFunc("GET /api/me/lists", h.MyLists)
	mux.HandleFunc("GET /api/me/tags", h.MyTags)
	mux.HandleFunc("GET /api/me/publications", h.MyPublications)
	mux.HandleFunc("GET /api/me/blocks", h.Related(block))
	mux.HandleFunc("GET /api/me/mutes", h.Related(mute))
	mux.HandleFunc("GET /api/me/suggestions/users", h.SuggestedUsers)

	// me: notifications
	mux.HandleFunc("GET /api/me/notifications", h.Notifications)
	mux.HandleFunc("POST /api/me/notifications/read", h.ReadNotifications)
	mux.HandleFunc("GET /api/me/notifications/stream", h.NotificationStream)
	mux.HandleFunc("POST /api/me/stream-ticket", h.StreamTicket)
	mux.HandleFunc("POST /api/unsubscribe", h.UnsubscribeLink)

	// posts
	mux.HandleFunc("GET /api/posts", h.ListPosts)
	mux.HandleFunc("GET /api/posts/trending", h.Trending)
	mux.HandleFunc("GET /api/slug/{slug}", h.GetPostBySlug)
	mux.HandleFunc("GET /api/posts/{id}", h.GetPost)
	mux.HandleFunc("POST /api/posts", h.CreatePost)
	mux.HandleFunc("POST /api/posts/import", h.ImportPost)
	mux.HandleFunc("PUT /api/posts/{id}", h.UpdatePost)
	mux.HandleFunc("DELETE /api/posts/{id}", h.DeletePost)
	mux.HandleFunc("POST /api/posts/{id}/view", h.ViewPost)
	mux.HandleFunc("POST /api/posts/{id}/read", h.ReadPost)
	mux.HandleFunc("POST /api/posts/{id}/like", h.LikePost)
	mux.HandleFunc("DELETE /api/posts/{id}/like", h.UnlikePost)
	mux.HandleFunc("POST /api/posts/{id}/clap", h.ClapPost)
	mux.HandleFunc("POST /api/posts/{id}/bookmark", h.Bookmark)
	mux.HandleFunc("DELETE /api/posts/{id}/bookmark", h.Unbookmark)
	mux.HandleFunc("GET /api/posts/{id}/related", h.RelatedPosts)
	mux.HandleFunc("GET /api/posts/{id}/series", h.PostSeries)
	mux.HandleFunc("GET /api/posts/{id}/highlights", h.ListHighlights)
	mux.HandleFunc("POST /api/posts/{id}/highlights", h.AddHighlight)
	mux.HandleFunc("DELETE /api/highlights/{id}", h.DeleteHighlight)
	mux.HandleFunc("GET /api/posts/{id}/revisions", h.ListRevisions)
	mux.HandleFunc("GET /api/posts/{id}/revisions/{version}", h.GetRevision)
	mux.HandleFunc("POST /api/posts/{id}/revisions/{version}/restore", h.RestoreRevision)

	// comments
	mux.HandleFunc("GET /api/posts/{id}/comments", h.ListComments)
	mux.HandleFunc("GET /api/posts/{id}/comments/stream", h.CommentStream)
	mux.HandleFunc("POST /api/posts/{id}/comments", h.AddComment)
	mux.HandleFunc("PUT /api/comments/{id}", h.EditComment)
	mux.HandleFunc("DELETE /api/comments/{id}", h.DeleteComment)
	mux.HandleFunc("POST /api/comments/{id}/like", h.LikeComment)
	mux.HandleFunc("DELETE /api/comments/{id}/like", h.UnlikeComment)

	// series
	mux.HandleFunc("POST /api/series", h.CreateSeries)
	mux.HandleFunc("GET /api/series/{slug}", h.GetSeries)
	mux.HandleFunc("PATCH /api/series/{slug}", h.UpdateSeries)
	mux.HandleFunc("DELETE /api/series/{slug}", h.DeleteSeries)
	mux.HandleFunc("PUT /api/series/{slug}/posts", h.SetSeriesPosts)

	// reading lists
	mux.HandleFunc("POST /api/lists", h.CreateList)
	mux.HandleFunc("GET /api/lists/{slug}", h.GetList)
	mux.HandleFunc("PATCH /api/lists/{slug}", h.UpdateList)
	mux.HandleFunc("DELETE /api/lists/{slug}", h.DeleteList)
	mux.HandleFunc("GET /api/lists/{slug}/posts", h.ListPostsOf)
	mux.HandleFunc("PUT /api/lists/{slug}/posts/{id}", h.AddToList)
	mux.HandleFunc("DELETE /api/lists/{slug}/posts/{id}", h.RemoveFromList)

	// taxonomy
	mux.HandleFunc("GET /api/categories", h.ListCategories)
	mux.HandleFunc("POST /api/categories", h.CreateCategory)
	mux.HandleFunc("DELETE /api/categories/{id}", h.DeleteCategory)
	mux.HandleFunc("GET /api/categories/{id}/posts", h.CategoryPosts)
	mux.HandleFunc("GET /api/labels", h.ListLabels)
	mux.HandleFunc("POST /api/labels", h.CreateLabel)
	mux.HandleFunc("DELETE /api/labels/{id}", h.DeleteLabel)
	mux.HandleFunc("GET /api/tags", h.ListTags)
	mux.HandleFunc("POST /api/tags/{tag}/follow", h.FollowTag)
	mux.HandleFunc("DELETE /api/tags/{tag}/follow", h.UnfollowTag)

	// users
	mux.HandleFunc("GET /api/users/{username}", h.Profile)
	mux.HandleFunc("GET /api/users/{username}/posts", h.UserPosts)
	mux.HandleFunc("GET /api/users/{username}/series", h.UserSeries)
	mux.HandleFunc("GET /api/users/{username}/lists", h.UserLists)
	mux.HandleFunc("GET /api/users/{username}/followers", h.Followers)
	mux.HandleFunc("GET /api/users/{username}/following", h.FollowingOf)
	mux.HandleFunc("POST /api/users/{username}/follow", h.Follow)
	mux.HandleFunc("DELETE /api/users/{username}/follow", h.Unfollow)
	mux.HandleFunc("POST /api/users/{username}/subscribe", h.Subscribe)
	mux.HandleFunc("DELETE /api/users/{username}/subscribe", h.Unsubscribe)
	mux.HandleFunc("POST /api/users/{username}/block", h.Relate(block, true))
	mux.HandleFunc("DELETE /api/users/{username}/block", h.Relate(block, false))
	mux.HandleFunc("POST /api/users/{username}/mute", h.Relate(mute, true))
	mux.HandleFunc("DELETE /api/users/{username}/mute", h.Relate(mute, false))

	// publications
	mux.HandleFunc("POST /api/publications", h.CreatePublication)
	mux.HandleFunc("GET /api/publications/{slug}", h.GetPublication)
	mux.HandleFunc("PATCH /api/publications/{slug}", h.UpdatePublication)
	mux.HandleFunc("DELETE /api/publications/{slug}", h.DeletePublication)
	mux.HandleFunc("GET /api/publications/{slug}/posts", h.PublicationPosts)
	mux.HandleFunc("GET /api/publications/{slug}/members", h.PublicationMembers)
	mux.HandleFunc("PUT /api/publications/{slug}/members/{username}", h.SetPublicationMember)
	mux.HandleFunc("DELETE /api/publications/{slug}/members/{username}", h.RemovePublicationMember)

	// moderation and admin
	mux.HandleFunc("POST /api/reports", h.CreateReport)
	mux.HandleFunc("GET /api/admin/reports", h.AdminReports)
	mux.HandleFunc("PUT /api/admin/reports/{id}", h.DecideReport)
	mux.HandleFunc("GET /api/admin/posts", h.AdminPosts)
	mux.HandleFunc("GET /api/admin/comments", h.AdminComments)
	mux.HandleFunc("GET /api/admin/users", h.AdminUsers)
	mux.HandleFunc("GET /api/admin/bans", h.ListBans)
	mux.HandleFunc("GET /api/admin/users/{username}/ban", h.GetBan)
	mux.HandleFunc("PUT /api/admin/users/{username}/ban", h.BanUser)
	mux.HandleFunc("DELETE /api/admin/users/{username}/ban", h.UnbanUser)
	mux.HandleFunc("GET /api/admin/stats", h.AdminStats)
	mux.HandleFunc("GET /api/admin/analytics", h.AdminAnalytics)

	// access control (the monolith's Guard)
	mux.HandleFunc("GET /api/guard/auth/me", h.GuardMe)
	mux.HandleFunc("GET /api/guard/roles", h.GuardRoles)
	mux.HandleFunc("POST /api/guard/roles", h.GuardCreateRole)
	mux.HandleFunc("DELETE /api/guard/roles/{name}", h.GuardDeleteRole)
	mux.HandleFunc("POST /api/guard/roles/{name}/permissions", h.GuardGrant)
	mux.HandleFunc("DELETE /api/guard/roles/{name}/permissions/{code}", h.GuardRevoke)
	mux.HandleFunc("GET /api/guard/roles/{name}/policies", h.GuardRolePolicies)
	mux.HandleFunc("GET /api/guard/permissions", h.GuardPermissions)
	mux.HandleFunc("GET /api/guard/policies", h.GuardPolicies)
	mux.HandleFunc("POST /api/guard/policies", h.GuardSavePolicy)
	mux.HandleFunc("PUT /api/guard/policies/{id}", h.GuardSavePolicy)
	mux.HandleFunc("DELETE /api/guard/policies/{id}", h.GuardDeletePolicy)
	mux.HandleFunc("GET /api/guard/users/{id}/sessions", h.GuardUserSessions)
	mux.HandleFunc("DELETE /api/guard/users/{id}/sessions", h.GuardRevokeUserSessions)
	mux.HandleFunc("GET /api/guard/audit", h.GuardAudit)

	// media
	mux.HandleFunc("POST /api/uploads", h.Upload)
	mux.HandleFunc("GET /api/uploads/{key...}", h.Download)

	// site
	mux.HandleFunc("GET /api/feed.xml", h.RSS)
	mux.HandleFunc("GET /api/users/{username}/feed.xml", h.UserRSS)
	mux.HandleFunc("GET /api/sitemap.xml", h.Sitemap)
	mux.HandleFunc("GET /api/prerender/{path...}", h.Prerender)
	mux.HandleFunc("GET /api/config", h.PublicConfig)
	mux.HandleFunc("POST /api/events", h.TrackEvent)
	mux.HandleFunc("GET /api/healthz", h.Healthz)
	mux.HandleFunc("/api/", h.NoRoute)

	return mw.Chain(mux,
		mw.Recover(d.Log),
		mw.RequestID(),
		mw.AccessLog(d.Log),
		mw.CORS(d.CORSOrigins),
		mw.IPRateLimit(d.Redis, d.RateLimit, d.AuthRateLimit, d.TrustProxy, d.Log),
		// refresh and logout take an expired session token on purpose.
		mw.Auth(d.Verifier, d.Redis, d.Log, "/api/auth/refresh", "/api/auth/logout"),
		gate(d),
		mw.UserRateLimit(d.Redis, d.RateLimit, d.Log),
		mw.Timeout(d.RequestTimeout, d.UploadTimeout),
	)
}

func gate(d Deps) mw.Middleware {
	if d.Policies == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	loc := d.Location
	if loc == nil {
		loc = time.UTC
	}
	return mw.AccessGate(d.Policies, d.TrustProxy, loc, d.Log)
}

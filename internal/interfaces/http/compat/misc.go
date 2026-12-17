package compat

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	analyticsv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/analytics/v1"

	contentv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/content/v1"
	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
)

const siteName = "iBlog"

func (h *Handler) PublicConfig(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	data(w, http.StatusOK, h.Config)
}

// trackEvent took client product events (signup_open, ...). They were not
// ported; accept and drop so clients keep working.
// TrackEvent takes the client's product events (sendBeacon posts
// text/plain; the body is JSON either way). Analytics not deployed: dropped.
func (h *Handler) TrackEvent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Visitor  string `json:"visitor"`
		Path     string `json:"path"`
		PostID   int64  `json:"post_id"`
		Value    int32  `json:"value"`
		Lang     string `json:"lang"`
		Referrer string `json:"referrer"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil {
		problem(w, r, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	if h.C.Analytics == nil {
		noContent(w)
		return
	}
	if _, err := h.C.Analytics.TrackClientEvent(rpc(r), &analyticsv1.TrackClientEventRequest{Name: in.Name, Visitor: in.Visitor,
		Path: in.Path, PostId: in.PostID, Value: in.Value, Lang: in.Lang, Referrer: in.Referrer}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) Healthz(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }

func (h *Handler) postURL(p Post) string {
	if p.Author != "" {
		return h.PublicURL + "/@" + p.Author + "/" + p.Slug
	}
	return h.PublicURL + "/p/" + p.Slug
}

// RSS.

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Items       []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	Description string `xml:"description"`
	Author      string `xml:"author,omitempty"`
	PubDate     string `xml:"pubDate"`
}

func writeXML(w http.ResponseWriter, ctype string, v any) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(v)
}

func (h *Handler) writeRSS(w http.ResponseWriter, ch rssChannel, ps []Post) {
	for _, p := range ps {
		pub := p.CreatedAt
		if p.PublishedAt != nil {
			pub = *p.PublishedAt
		}
		desc := p.Subtitle
		if desc == "" {
			desc = p.Title
		}
		ch.Items = append(ch.Items, rssItem{Title: p.Title, Link: h.postURL(p), GUID: h.postURL(p), Description: desc,
			Author: p.Author, PubDate: pub.UTC().Format(time.RFC1123Z)})
	}
	writeXML(w, "application/rss+xml; charset=utf-8", rssFeed{Version: "2.0", Channel: ch})
}

func (h *Handler) latest(r *http.Request, author int64) ([]Post, error) {
	res, err := h.C.Content.ListPosts(rpc(r), &contentv1.ListPostsRequest{AuthorId: author, Limit: 20})
	if err != nil {
		return nil, err
	}
	return h.posts(r, res.GetPosts(), false)
}

func (h *Handler) RSS(w http.ResponseWriter, r *http.Request) {
	ps, err := h.latest(r, 0)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writeRSS(w, rssChannel{Title: siteName, Link: h.PublicURL, Description: "Latest posts"}, ps)
}

func (h *Handler) UserRSS(w http.ResponseWriter, r *http.Request) {
	res, err := h.C.Identity.GetUser(rpc(r), &identityv1.GetUserRequest{By: &identityv1.GetUserRequest_Username{Username: r.PathValue("username")}})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u := res.GetUser()
	ps, err := h.latest(r, u.GetId())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	title := u.GetDisplayName()
	if title == "" {
		title = u.GetUsername()
	}
	desc := u.GetBio()
	if desc == "" {
		desc = "Posts by " + title
	}
	h.writeRSS(w, rssChannel{Title: title + " — " + siteName, Link: h.PublicURL + "/@" + u.GetUsername(), Description: desc}, ps)
}

// sitemapMax bounds the sitemap (the protocol's own limit is 50k URLs).
const sitemapMax = 50_000

func (h *Handler) Sitemap(w http.ResponseWriter, r *http.Request) {
	type loc struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	}
	set := struct {
		XMLName xml.Name `xml:"urlset"`
		NS      string   `xml:"xmlns,attr"`
		URLs    []loc    `xml:"url"`
	}{NS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: []loc{{h.PublicURL + "/", h.now().Format(time.DateOnly)}}}
	cursor := ""
	for len(set.URLs) < sitemapMax {
		res, err := h.C.Content.ListPosts(rpc(r), &contentv1.ListPostsRequest{Limit: 50, Cursor: cursor})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		ps, err := h.posts(r, res.GetPosts(), false)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		for _, p := range ps {
			set.URLs = append(set.URLs, loc{h.postURL(p), p.UpdatedAt.UTC().Format(time.DateOnly)})
		}
		if cursor = res.GetNextCursor(); cursor == "" {
			break
		}
	}
	writeXML(w, "application/xml; charset=utf-8", set)
}

// Prerender: crawlers and link previews get meta tags (the web server sends
// bots here); people get the single-page app.

type seoMeta struct {
	Site, Title, Description, URL, Type, Image, Feed string
	Published, Modified, Author                      string
	Tags                                             []string
}

var prerenderTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<meta name="description" content="{{.Description}}">
<link rel="canonical" href="{{.URL}}">
<meta property="og:site_name" content="{{.Site}}">
<meta property="og:type" content="{{.Type}}">
<meta property="og:title" content="{{.Title}}">
<meta property="og:description" content="{{.Description}}">
<meta property="og:url" content="{{.URL}}">
{{- if .Image}}
<meta property="og:image" content="{{.Image}}">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:image" content="{{.Image}}">
{{- else}}
<meta name="twitter:card" content="summary">
{{- end}}
<meta name="twitter:title" content="{{.Title}}">
<meta name="twitter:description" content="{{.Description}}">
{{- if .Published}}
<meta property="article:published_time" content="{{.Published}}">
<meta property="article:modified_time" content="{{.Modified}}">
<meta property="article:author" content="{{.Author}}">
{{- range .Tags}}
<meta property="article:tag" content="{{.}}">
{{- end}}
{{- end}}
{{- if .Feed}}
<link rel="alternate" type="application/rss+xml" href="{{.Feed}}">
{{- end}}
</head>
<body><h1>{{.Title}}</h1><p>{{.Description}}</p></body>
</html>
`))

func (h *Handler) absURL(u string) string {
	if u == "" || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		return u
	}
	return h.PublicURL + u
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (h *Handler) pageFor(r *http.Request, path string) (seoMeta, error) {
	switch {
	case path == "":
		return seoMeta{Title: siteName, Type: "website", URL: h.PublicURL + "/", Feed: h.PublicURL + "/api/feed.xml",
			Description: siteName + " — stories, ideas and expertise from writers on any topic."}, nil
	case strings.HasPrefix(path, "p/"):
		return h.postPage(r, strings.TrimPrefix(path, "p/"))
	case strings.HasPrefix(path, "tag/"):
		tag := strings.TrimPrefix(path, "tag/")
		return seoMeta{Title: "#" + tag, Type: "website", URL: h.PublicURL + "/tag/" + tag,
			Description: "Stories about " + tag + " on " + siteName + "."}, nil
	case strings.HasPrefix(path, "@"):
		username, slug, _ := strings.Cut(strings.TrimPrefix(path, "@"), "/")
		if slug != "" {
			return h.postPage(r, slug)
		}
		res, err := h.C.Identity.GetUser(rpc(r), &identityv1.GetUserRequest{By: &identityv1.GetUserRequest_Username{Username: username}})
		if err != nil {
			return seoMeta{}, err
		}
		u := res.GetUser()
		name := u.GetDisplayName()
		if name == "" {
			name = u.GetUsername()
		}
		desc := u.GetBio()
		if desc == "" {
			desc = "Stories by " + name + " on " + siteName + "."
		}
		return seoMeta{Title: name, Type: "profile", URL: h.PublicURL + "/@" + u.GetUsername(), Image: h.absURL(u.GetAvatarUrl()),
			Description: clip(desc, 200), Feed: h.PublicURL + "/api/users/" + u.GetUsername() + "/feed.xml"}, nil
	}
	return seoMeta{}, notFound("page")
}

func (h *Handler) postPage(r *http.Request, slug string) (seoMeta, error) {
	res, err := h.C.Content.GetPost(rpc(r), &contentv1.GetPostRequest{By: &contentv1.GetPostRequest_Slug{Slug: slug}})
	if err != nil {
		return seoMeta{}, err
	}
	ps, err := h.posts(r, []*contentv1.Post{res.GetPost()}, false)
	if err != nil {
		return seoMeta{}, err
	}
	p := ps[0]
	desc := p.Subtitle
	if desc == "" {
		desc = res.GetPost().GetExcerpt()
	}
	m := seoMeta{Title: p.Title, Type: "article", URL: h.postURL(p), Image: h.absURL(p.CoverURL), Description: clip(desc, 200),
		Modified: p.UpdatedAt.Format(time.RFC3339), Author: p.Author, Tags: p.Tags}
	if p.PublishedAt != nil {
		m.Published = p.PublishedAt.Format(time.RFC3339)
	}
	return m, nil
}

func (h *Handler) Prerender(w http.ResponseWriter, r *http.Request) {
	m, err := h.pageFor(r, strings.Trim(r.PathValue("path"), "/"))
	code := http.StatusOK
	if err != nil {
		code = http.StatusNotFound
		m = seoMeta{Title: "Not found", Description: "This page does not exist.", URL: h.PublicURL + "/", Type: "website"}
	}
	m.Site = siteName
	if m.Title != m.Site && code == http.StatusOK {
		m.Title += " — " + m.Site
	}
	var buf bytes.Buffer
	if err := prerenderTmpl.Execute(&buf, m); err != nil {
		problem(w, r, http.StatusInternalServerError, "internal", "render failed")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

// Uploads go to media. Its answer is wrapped in the monolith's envelope;
// /api/uploads/{key} downloads are served from media's /v1/uploads.

func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		h.fail(w, r, errNotDeployed)
		return
	}
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/v1/uploads"
	rec := httptest.NewRecorder()
	h.Uploads.ServeHTTP(rec, r2)
	if rec.Code >= 300 {
		var e struct{ Code, Message string }
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		problem(w, r, rec.Code, e.Code, e.Message)
		return
	}
	var out struct {
		URL          string            `json:"url"`
		ThumbnailURL string            `json:"thumbnail_url"`
		Variants     map[string]string `json:"variants"`
		SrcSet       string            `json:"srcset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.fail(w, r, err)
		return
	}
	var set []string
	for width, u := range out.Variants {
		set = append(set, u+" "+strings.TrimSuffix(width, "w")+"w")
	}
	out.SrcSet = strings.Join(set, ", ")
	data(w, http.StatusCreated, out)
}

func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		h.fail(w, r, errNotDeployed)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/v1/uploads/" + r.PathValue("key")
	h.Uploads.ServeHTTP(w, r2)
}

// ImportPost creates a draft from a public web page (content refuses
// private addresses).
func (h *Handler) ImportPost(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Content.ImportPost(rpc(r), &contentv1.ImportPostRequest{Url: in.URL})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePost(w, r, res.GetPost(), http.StatusCreated)
}

// NoRoute answers /api paths no route matched.
func (h *Handler) NoRoute(w http.ResponseWriter, r *http.Request) {
	problem(w, r, http.StatusNotFound, "not_found", "no such route")
}

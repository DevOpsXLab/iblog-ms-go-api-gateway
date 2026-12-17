package compat

import (
	"net/http"
	"time"

	publicationv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/publication/v1"
)

type Publication struct {
	ID          int64     `json:"id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	AvatarURL   string    `json:"avatar_url"`
	CreatedAt   time.Time `json:"created_at"`
	Members     int       `json:"members"`
	Posts       int       `json:"posts"`
	MyRole      string    `json:"my_role"`
}

type Member struct {
	UserID      int64     `json:"user_id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	AvatarURL   string    `json:"avatar_url"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

var roleNames = map[publicationv1.MemberRole]string{
	publicationv1.MemberRole_MEMBER_ROLE_OWNER:  "owner",
	publicationv1.MemberRole_MEMBER_ROLE_EDITOR: "editor",
	publicationv1.MemberRole_MEMBER_ROLE_WRITER: "writer",
}

func roleFromName(s string) publicationv1.MemberRole {
	for k, v := range roleNames {
		if v == s {
			return k
		}
	}
	return publicationv1.MemberRole_MEMBER_ROLE_UNSPECIFIED
}

func publicationView(p *publicationv1.Publication, viewer int64) Publication {
	v := Publication{ID: p.GetId(), Slug: p.GetSlug(), Name: p.GetName(), Description: p.GetDescription(),
		AvatarURL: p.GetAvatarUrl(), Members: len(p.GetMembers())}
	for _, m := range p.GetMembers() {
		if m.GetUserId() == viewer && viewer != 0 {
			v.MyRole = roleNames[m.GetRole()]
		}
	}
	return v
}

func (h *Handler) writePublication(w http.ResponseWriter, r *http.Request, p *publicationv1.Publication, code int) {
	data(w, code, publicationView(p, h.viewer(r)))
}

func (h *Handler) publicationBySlug(r *http.Request) (*publicationv1.Publication, error) {
	res, err := h.C.Publication.GetPublication(rpc(r), &publicationv1.GetPublicationRequest{
		By: &publicationv1.GetPublicationRequest_Slug{Slug: r.PathValue("slug")}})
	return res.GetPublication(), err
}

type publicationInput struct {
	Slug        string  `json:"slug"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	AvatarURL   *string `json:"avatar_url"`
}

func (h *Handler) CreatePublication(w http.ResponseWriter, r *http.Request) {
	var in publicationInput
	if !decode(w, r, &in) {
		return
	}
	ctx := rpc(r)
	res, err := h.C.Publication.CreatePublication(ctx, &publicationv1.CreatePublicationRequest{Slug: in.Slug, Name: val(in.Name), Description: val(in.Description)})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := res.GetPublication()
	if in.AvatarURL != nil && *in.AvatarURL != "" {
		up, err := h.C.Publication.UpdatePublication(ctx, &publicationv1.UpdatePublicationRequest{Id: p.GetId(), AvatarUrl: in.AvatarURL})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		p = up.GetPublication()
	}
	h.writePublication(w, r, p, http.StatusCreated)
}

func (h *Handler) GetPublication(w http.ResponseWriter, r *http.Request) {
	p, err := h.publicationBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePublication(w, r, p, http.StatusOK)
}

func (h *Handler) UpdatePublication(w http.ResponseWriter, r *http.Request) {
	var in publicationInput
	if !decode(w, r, &in) {
		return
	}
	cur, err := h.publicationBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	res, err := h.C.Publication.UpdatePublication(rpc(r), &publicationv1.UpdatePublicationRequest{Id: cur.GetId(),
		Name: in.Name, Description: in.Description, AvatarUrl: in.AvatarURL})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.writePublication(w, r, res.GetPublication(), http.StatusOK)
}

func (h *Handler) DeletePublication(w http.ResponseWriter, r *http.Request) {
	cur, err := h.publicationBySlug(r)
	if err == nil {
		_, err = h.C.Publication.DeletePublication(rpc(r), &publicationv1.DeletePublicationRequest{Id: cur.GetId()})
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) PublicationPosts(w http.ResponseWriter, r *http.Request) {
	cur, err := h.publicationBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := listQuery(r)
	q.PublicationId = cur.GetId()
	h.listing(w, r, q)
}

func (h *Handler) PublicationMembers(w http.ResponseWriter, r *http.Request) {
	cur, err := h.publicationBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ids := make([]int64, 0, len(cur.GetMembers()))
	for _, m := range cur.GetMembers() {
		ids = append(ids, m.GetUserId())
	}
	names, err := h.users(rpc(r), ids)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := []Member{}
	for _, m := range cur.GetMembers() {
		u := names[m.GetUserId()]
		out = append(out, Member{UserID: m.GetUserId(), Username: u.GetUsername(), DisplayName: u.GetDisplayName(),
			AvatarURL: u.GetAvatarUrl(), Role: roleNames[m.GetRole()]})
	}
	data(w, http.StatusOK, out)
}

func (h *Handler) SetPublicationMember(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Role string `json:"role"`
	}
	if !decode(w, r, &in) {
		return
	}
	h.member(w, r, func(pub, user int64) error {
		_, err := h.C.Publication.SetMember(rpc(r), &publicationv1.SetMemberRequest{PublicationId: pub, UserId: user, Role: roleFromName(in.Role)})
		return err
	})
}

func (h *Handler) RemovePublicationMember(w http.ResponseWriter, r *http.Request) {
	h.member(w, r, func(pub, user int64) error {
		_, err := h.C.Publication.RemoveMember(rpc(r), &publicationv1.RemoveMemberRequest{PublicationId: pub, UserId: user})
		return err
	})
}

func (h *Handler) member(w http.ResponseWriter, r *http.Request, do func(pub, user int64) error) {
	cur, err := h.publicationBySlug(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	uid, err := h.userID(r, r.PathValue("username"))
	if err == nil {
		err = do(cur.GetId(), uid)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) MyPublications(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	res, err := h.C.Publication.ListMyPublications(rpc(r), &publicationv1.ListMyPublicationsRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := []Publication{}
	for _, p := range res.GetPublications() {
		out = append(out, publicationView(p, uid))
	}
	data(w, http.StatusOK, out)
}

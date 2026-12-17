package compat

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
)

// The monolith's Guard admin API (/api/guard/*), served by identity's
// AccessService. Shapes follow the admin panel's schemas.

type GuardPermission struct {
	Resource    string `json:"resource"`
	Action      string `json:"action"`
	Description string `json:"description,omitempty"`
	Code        string `json:"code,omitempty"`
}

type GuardRole struct {
	Name        string            `json:"name"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	IsSystem    bool              `json:"is_system"`
	Wildcard    bool              `json:"wildcard"`
	Permissions []GuardPermission `json:"permissions"`
}

type GuardPolicy struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Resource string          `json:"resource"`
	Action   string          `json:"action"`
	Effect   string          `json:"effect"`
	Priority int32           `json:"priority"`
	Enabled  bool            `json:"enabled"`
	Roles    []string        `json:"roles"`
	Root     json.RawMessage `json:"root"`
}

type GuardAuditEvent struct {
	ID         string          `json:"id"`
	OccurredAt time.Time       `json:"occurred_at"`
	ActorID    string          `json:"actor_id"`
	Action     string          `json:"action"`
	Target     string          `json:"target"`
	Success    bool            `json:"success"`
	IP         string          `json:"ip"`
	UserAgent  string          `json:"user_agent"`
	Metadata   json.RawMessage `json:"metadata"`
}

func guardPermission(p *identityv1.Permission) GuardPermission {
	return GuardPermission{Resource: p.GetResource(), Action: p.GetAction(), Description: p.GetDescription(), Code: p.GetCode()}
}

func guardRoles(rs []*identityv1.Role) []GuardRole {
	out := make([]GuardRole, len(rs))
	for i, r := range rs {
		ps := make([]GuardPermission, len(r.GetPermissions()))
		for j, p := range r.GetPermissions() {
			ps[j] = guardPermission(p)
		}
		out[i] = GuardRole{Name: r.GetName(), Title: r.GetTitle(), Description: r.GetDescription(),
			IsSystem: r.GetIsSystem(), Wildcard: r.GetWildcard(), Permissions: ps}
	}
	return out
}

func guardPolicy(p *identityv1.Policy) GuardPolicy {
	root := json.RawMessage("null")
	if p.GetRootJson() != "" {
		root = json.RawMessage(p.GetRootJson())
	}
	roles := p.GetRoles()
	if roles == nil {
		roles = []string{}
	}
	return GuardPolicy{ID: p.GetId(), Name: p.GetName(), Resource: p.GetResource(), Action: p.GetAction(), Effect: p.GetEffect(),
		Priority: p.GetPriority(), Enabled: p.GetEnabled(), Roles: roles, Root: root}
}

func (h *Handler) guardPolicies(w http.ResponseWriter, r *http.Request, role string) {
	res, err := h.C.Access.ListPolicies(rpc(r), &identityv1.ListPoliciesRequest{Role: role})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]GuardPolicy, len(res.GetPolicies()))
	for i, p := range res.GetPolicies() {
		out[i] = guardPolicy(p)
	}
	page(w, out, pageMeta(len(out), len(out), ""))
}

func (h *Handler) GuardMe(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	res, err := h.C.Access.GetMyAccess(rpc(r), &identityv1.GetMyAccessRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, map[string]any{"roles": guardRoles(res.GetRoles())})
}

func (h *Handler) GuardRoles(w http.ResponseWriter, r *http.Request) {
	res, err := h.C.Access.ListRoles(rpc(r), &identityv1.ListRolesRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := guardRoles(res.GetRoles())
	page(w, out, pageMeta(len(out), len(out), ""))
}

func (h *Handler) GuardCreateRole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name, Title, Description string
		Wildcard                 bool
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Access.CreateRole(rpc(r), &identityv1.CreateRoleRequest{Name: in.Name, Title: in.Title, Description: in.Description, Wildcard: in.Wildcard})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusCreated, guardRoles([]*identityv1.Role{res.GetRole()})[0])
}

func (h *Handler) GuardDeleteRole(w http.ResponseWriter, r *http.Request) {
	if _, err := h.C.Access.DeleteRole(rpc(r), &identityv1.DeleteRoleRequest{Name: r.PathValue("name")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) GuardGrant(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code string }
	if !decode(w, r, &in) {
		return
	}
	if _, err := h.C.Access.GrantPermission(rpc(r), &identityv1.GrantPermissionRequest{Role: r.PathValue("name"), Code: in.Code}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) GuardRevoke(w http.ResponseWriter, r *http.Request) {
	if _, err := h.C.Access.RevokePermission(rpc(r), &identityv1.RevokePermissionRequest{Role: r.PathValue("name"), Code: r.PathValue("code")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) GuardPermissions(w http.ResponseWriter, r *http.Request) {
	res, err := h.C.Access.ListPermissions(rpc(r), &identityv1.ListPermissionsRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]GuardPermission, len(res.GetPermissions()))
	for i, p := range res.GetPermissions() {
		out[i] = guardPermission(p)
	}
	page(w, out, pageMeta(len(out), len(out), ""))
}

func (h *Handler) GuardPolicies(w http.ResponseWriter, r *http.Request) { h.guardPolicies(w, r, "") }

func (h *Handler) GuardRolePolicies(w http.ResponseWriter, r *http.Request) {
	h.guardPolicies(w, r, r.PathValue("name"))
}

func (h *Handler) GuardSavePolicy(w http.ResponseWriter, r *http.Request) {
	var in GuardPolicy
	if !decode(w, r, &in) {
		return
	}
	root := ""
	if len(in.Root) > 0 && string(in.Root) != "null" {
		root = string(in.Root)
	}
	code := http.StatusCreated
	id := r.PathValue("id")
	if id != "" {
		code = http.StatusOK
	}
	res, err := h.C.Access.SavePolicy(rpc(r), &identityv1.SavePolicyRequest{Policy: &identityv1.Policy{
		Id: id, Name: in.Name, Resource: in.Resource, Action: in.Action, Effect: in.Effect,
		Priority: in.Priority, Enabled: in.Enabled, Roles: in.Roles, RootJson: root,
	}})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, code, guardPolicy(res.GetPolicy()))
}

func (h *Handler) GuardDeletePolicy(w http.ResponseWriter, r *http.Request) {
	if _, err := h.C.Access.DeletePolicy(rpc(r), &identityv1.DeletePolicyRequest{Id: r.PathValue("id")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) GuardUserSessions(w http.ResponseWriter, r *http.Request) {
	uid, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	res, err := h.C.Access.ListUserSessions(rpc(r), &identityv1.ListUserSessionsRequest{UserId: uid})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]SessionInfo, 0, len(res.GetSessions()))
	for _, s := range res.GetSessions() {
		out = append(out, SessionInfo{ID: s.GetId(), CreatedAt: ts(s.GetCreatedAt()), LastSeenAt: ts(s.GetCreatedAt()), ExpiresAt: ts(s.GetExpiresAt())})
	}
	page(w, out, pageMeta(len(out), len(out), ""))
}

func (h *Handler) GuardRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	uid, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.C.Access.RevokeUserSessions(rpc(r), &identityv1.RevokeUserSessionsRequest{UserId: uid}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) GuardAudit(w http.ResponseWriter, r *http.Request) {
	actor, _ := strconv.ParseInt(r.URL.Query().Get("actor_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := h.C.Access.ListAudit(rpc(r), &identityv1.ListAuditRequest{ActorId: actor, Limit: int32(min(max(limit, 0), 500))})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]GuardAuditEvent, len(res.GetEvents()))
	for i, e := range res.GetEvents() {
		actorID := ""
		if e.GetActorId() != 0 {
			actorID = strconv.FormatInt(e.GetActorId(), 10)
		}
		meta := json.RawMessage(e.GetMetadataJson())
		if len(meta) == 0 || string(meta) == "null" {
			meta = json.RawMessage("{}")
		}
		out[i] = GuardAuditEvent{ID: e.GetId(), OccurredAt: ts(e.GetOccurredAt()), ActorID: actorID, Action: e.GetAction(),
			Target: e.GetTarget(), Success: e.GetSuccess(), IP: e.GetIp(), UserAgent: e.GetUserAgent(), Metadata: meta}
	}
	page(w, out, pageMeta(len(out), len(out), ""))
}

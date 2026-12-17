package compat

import (
	"context"
	"net/http"
	"strings"
	"time"

	identityv1 "github.com/iBlog/iblog-ms-go-api-gateway/gen/iblog/identity/v1"
)

// Sessions. The monolith handed out one opaque session token that also
// refreshed itself. Identity hands out an access JWT and a refresh token.
// Compat gives the client the access token as its "session token" and keeps
// the refresh token here, under a hash of that access token, so it never
// travels with every request. POST /api/auth/refresh with the old (possibly
// expired) token swaps both.

// Session is the monolith's sign-in answer.
type Session struct {
	Token       string    `json:"token,omitempty"`
	ExpiresAt   time.Time `json:"expires_at,omitzero"`
	User        *User     `json:"user,omitempty"`
	MFARequired bool      `json:"mfa_required,omitempty"`
	MFAToken    string    `json:"mfa_token,omitempty"`
}

func bearer(r *http.Request) string {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return tok
}

// session stores the refresh token behind the access token and returns the
// client's view.
func (h *Handler) session(ctx context.Context, u *identityv1.User, t *identityv1.TokenPair) (Session, error) {
	if err := h.Sessions.Remember(ctx, t.GetAccessToken(), t.GetRefreshToken(), ts(t.GetRefreshExpiresAt())); err != nil {
		return Session{}, err
	}
	s := Session{Token: t.GetAccessToken(), ExpiresAt: ts(t.GetAccessExpiresAt())}
	if u != nil {
		v := userView(u)
		s.User = &v
	}
	return s, nil
}

type registerInput struct {
	Username     string `json:"username"`
	Email        string `json:"email"`
	Password     string `json:"password"`
	CaptchaToken string `json:"captcha_token"`
	Website      string `json:"website"` // honeypot
}

func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	var in registerInput
	if !decode(w, r, &in) {
		return
	}
	if in.Website != "" {
		problem(w, r, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := h.C.Identity.Register(rpc(r), &identityv1.RegisterRequest{Username: in.Username, Email: in.Email, Password: in.Password})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	s, err := h.session(r.Context(), res.GetUser(), res.GetTokens())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusCreated, s)
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.Login(rpc(r), &identityv1.LoginRequest{Login: in.Login, Password: in.Password})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if t := res.GetMfaToken(); t != "" {
		data(w, http.StatusOK, Session{MFARequired: true, MFAToken: t})
		return
	}
	s, err := h.session(r.Context(), res.GetUser(), res.GetTokens())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, s)
}

func (h *Handler) LoginMFA(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MFAToken string `json:"mfa_token"`
		Code     string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.LoginMfa(rpc(r), &identityv1.LoginMfaRequest{MfaToken: in.MFAToken, Code: in.Code})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	s, err := h.session(r.Context(), res.GetUser(), res.GetTokens())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, s)
}

// refresh swaps the session token. The old one may already be expired, so
// the edge lets this path through without verifying it.
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	old := bearer(r)
	if old == "" {
		problem(w, r, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	refresh, found, err := h.Sessions.Take(r.Context(), old)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !found {
		problem(w, r, http.StatusUnauthorized, "auth.refresh_invalid", "session expired, sign in again")
		return
	}
	res, err := h.C.Identity.Refresh(r.Context(), &identityv1.RefreshRequest{RefreshToken: refresh})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	s, err := h.session(r.Context(), nil, res.GetTokens())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// The monolith answered with the user too.
	ctx := withBearer(r.Context(), s.Token)
	if u, err := h.C.Identity.GetUser(ctx, &identityv1.GetUserRequest{By: &identityv1.GetUserRequest_Id{Id: subject(s.Token)}}); err == nil {
		v := userView(u.GetUser())
		s.User = &v
	}
	data(w, http.StatusOK, s)
}

// logout ends this session. An expired token still logs out locally.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	tok := bearer(r)
	if tok == "" {
		noContent(w)
		return
	}
	refresh, _, _ := h.Sessions.Take(r.Context(), tok)
	if refresh != "" {
		// Best effort: the refresh token is gone from here either way.
		if _, err := h.C.Identity.Logout(rpc(r), &identityv1.LogoutRequest{RefreshToken: refresh}); err != nil {
			h.Log.WarnContext(r.Context(), "compat logout", "err", err)
		}
	}
	noContent(w)
}

func (h *Handler) LogoutAll(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	if _, err := h.C.Identity.Logout(rpc(r), &identityv1.LogoutRequest{All: true}); err != nil {
		h.fail(w, r, err)
		return
	}
	_ = h.Sessions.Forget(r.Context(), bearer(r))
	noContent(w)
}

func (h *Handler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, err := h.C.Identity.RequestPasswordReset(rpc(r), &identityv1.RequestPasswordResetRequest{Email: in.Email}); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, err := h.C.Identity.ResetPassword(rpc(r), &identityv1.ResetPasswordRequest{Token: in.Token, NewPassword: in.Password}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, err := h.C.Identity.VerifyEmail(rpc(r), &identityv1.VerifyEmailRequest{Token: in.Code}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) ResendVerification(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	if _, err := h.C.Identity.SendEmailVerification(rpc(r), &identityv1.SendEmailVerificationRequest{}); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	uid, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	res, err := h.C.Identity.GetUser(rpc(r), &identityv1.GetUserRequest{By: &identityv1.GetUserRequest_Id{Id: uid}})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, userView(res.GetUser()))
}

func (h *Handler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		DisplayName *string `json:"display_name"`
		Bio         *string `json:"bio"`
		AvatarURL   *string `json:"avatar_url"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.UpdateProfile(rpc(r), &identityv1.UpdateProfileRequest{DisplayName: in.DisplayName, Bio: in.Bio, AvatarUrl: in.AvatarURL})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, userView(res.GetUser()))
}

func (h *Handler) DeleteMe(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.RequestDeletion(rpc(r), &identityv1.RequestDeletionRequest{Password: in.Password})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusAccepted, map[string]time.Time{"purge_at": ts(res.GetPurgeAt())})
}

func (h *Handler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.ChangePassword(rpc(r), &identityv1.ChangePasswordRequest{CurrentPassword: in.OldPassword, NewPassword: in.NewPassword})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	_ = h.Sessions.Forget(r.Context(), bearer(r))
	s, err := h.session(r.Context(), nil, res.GetTokens())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, s)
}

// SessionInfo is one signed-in device. Identity keeps no IP or user agent.
type SessionInfo struct {
	ID         string    `json:"id"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Current    bool      `json:"current"`
}

func (h *Handler) MySessions(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	res, err := h.C.Identity.ListSessions(rpc(r), &identityv1.ListSessionsRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := make([]SessionInfo, 0, len(res.GetSessions()))
	for _, s := range res.GetSessions() {
		out = append(out, SessionInfo{ID: s.GetId(), CreatedAt: ts(s.GetCreatedAt()), LastSeenAt: ts(s.GetCreatedAt()), ExpiresAt: ts(s.GetExpiresAt()), Current: s.GetCurrent()})
	}
	page(w, out, pageMeta(len(out), len(out), ""))
}

func (h *Handler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	if _, err := h.C.Identity.RevokeSession(rpc(r), &identityv1.RevokeSessionRequest{Id: r.PathValue("id")}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

// MFA.

func (h *Handler) MfaSetup(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	_ = decodeOptional(r, &in)
	res, err := h.C.Identity.StartMfa(rpc(r), &identityv1.StartMfaRequest{Password: in.Password})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, map[string]string{"secret": res.GetSecret(), "otpauth_url": res.GetOtpauthUrl()})
}

func (h *Handler) MfaEnable(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.ConfirmMfa(rpc(r), &identityv1.ConfirmMfaRequest{Code: in.Code})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, map[string][]string{"backup_codes": res.GetBackupCodes()})
}

func (h *Handler) MfaDisable(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, err := h.C.Identity.DisableMfa(rpc(r), &identityv1.DisableMfaRequest{Password: in.Password, Code: in.Code}); err != nil {
		h.fail(w, r, err)
		return
	}
	noContent(w)
}

func (h *Handler) MfaBackupCodes(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	res, err := h.C.Identity.RegenerateBackupCodes(rpc(r), &identityv1.RegenerateBackupCodesRequest{Code: in.Code})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, map[string][]string{"backup_codes": res.GetBackupCodes()})
}

func (h *Handler) MfaStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireUser(w, r); !ok {
		return
	}
	res, err := h.C.Identity.GetMfaStatus(rpc(r), &identityv1.GetMfaStatusRequest{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	data(w, http.StatusOK, struct {
		Enabled     bool       `json:"enabled"`
		EnabledAt   *time.Time `json:"enabled_at,omitempty"`
		BackupCodes int32      `json:"backup_codes_left"`
	}{res.GetEnabled(), tsp(res.GetEnabledAt()), res.GetBackupCodesLeft()})
}

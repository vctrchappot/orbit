package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

const actorTypeCtxKey ctxKey = "auth_actor_type"

var AllAPIScopes = []string{
	"read:devices",
	"read:audit",
	"read:workflows",
	"write:wake",
	"write:actions",
	"write:workflows",
}

func actorTypeFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(actorTypeCtxKey).(string); ok && v != "" {
		return v
	}
	return "user"
}

func (s *Server) authenticateBearerAPIToken(r *http.Request) (model.User, model.APIToken, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(hdr, "Bearer ") {
		return model.User{}, model.APIToken{}, false
	}
	raw := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
	if !strings.HasPrefix(raw, "chm_") {
		return model.User{}, model.APIToken{}, false
	}
	u, tok, err := s.store.AuthenticateAPIToken(r.Context(), auth.HashToken(raw))
	if err != nil {
		return model.User{}, model.APIToken{}, false
	}
	return u, tok, true
}

// requiredScopeForAPIToken defines the exact endpoints accessible via scoped chm_ API tokens.
// Sensitive management routes (user/token/enrollment management, device deletion, SSH, file writes)
// are strictly forbidden for API tokens.
func requiredScopeForAPIToken(method, path string) (scope string, allowed bool) {
	switch method {
	case http.MethodGet:
		switch {
		case path == "/api/v1/capabilities" || path == "/api/v1/auth/me" || path == "/api/v1/diagnostics":
			return "read:devices", true
		case path == "/api/v1/devices" || path == "/api/v1/energy" || strings.HasPrefix(path, "/api/v1/devices/"):
			if strings.Contains(path, "/files") || strings.Contains(path, "/security") {
				return "", false
			}
			return "read:devices", true
		case path == "/api/v1/audit-logs" || path == "/api/v1/wake-requests" || path == "/api/v1/actions" || path == "/api/v1/sessions":
			return "read:audit", true
		case path == "/api/v1/workflows" || path == "/api/v1/jobs" || strings.HasPrefix(path, "/api/v1/jobs/"):
			return "read:workflows", true
		default:
			return "", false
		}
	case http.MethodPost:
		switch {
		case strings.HasPrefix(path, "/api/v1/devices/") && strings.HasSuffix(path, "/probe"):
			return "read:devices", true
		case strings.HasPrefix(path, "/api/v1/devices/") && strings.HasSuffix(path, "/wake"):
			return "write:wake", true
		case strings.HasPrefix(path, "/api/v1/devices/") && strings.HasSuffix(path, "/actions"):
			return "write:actions", true
		case strings.HasPrefix(path, "/api/v1/workflows/") && strings.HasSuffix(path, "/run"):
			return "write:workflows", true
		case strings.HasPrefix(path, "/api/v1/jobs/") && strings.HasSuffix(path, "/cancel"):
			return "write:workflows", true
		default:
			return "", false
		}
	default:
		return "", false
	}
}

func (s *Server) handleListAPITokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.ListAPITokens(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list API tokens")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tokens":           tokens,
		"available_scopes": AllAPIScopes,
	})
}

func (s *Server) handleCreateAPIToken(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	var req struct {
		Name          string     `json:"name"`
		Role          model.Role `json:"role"`
		Scopes        []string   `json:"scopes"`
		ExpiresInDays *int       `json:"expires_in_days"`
		Password      string     `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_name", "Token name must be 1–100 characters")
		return
	}
	if len(req.Scopes) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_scopes", "At least one scope is required")
		return
	}
	dedup := make([]string, 0, len(req.Scopes))
	hasWrite := false
	for _, sc := range req.Scopes {
		sc = strings.TrimSpace(sc)
		if !slices.Contains(AllAPIScopes, sc) {
			writeError(w, http.StatusBadRequest, "invalid_scope", "Unknown scope: "+sc)
			return
		}
		if !slices.Contains(dedup, sc) {
			dedup = append(dedup, sc)
		}
		if strings.HasPrefix(sc, "write:") {
			hasWrite = true
		}
	}

	role := req.Role
	if role == "" {
		if hasWrite {
			role = model.RoleOperator
		} else {
			role = model.RoleViewer
		}
	}
	if role != model.RoleViewer && role != model.RoleOperator && role != model.RoleAdmin {
		writeError(w, http.StatusBadRequest, "invalid_role", "Role must be viewer, operator, or admin")
		return
	}
	if role.Level() > u.Role.Level() {
		writeError(w, http.StatusForbidden, "forbidden", "Cannot mint a token with a higher role than your own")
		return
	}

	var exp *time.Time
	if req.ExpiresInDays != nil && *req.ExpiresInDays > 0 {
		days := *req.ExpiresInDays
		if days > 365 {
			days = 365
		}
		t := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)
		exp = &t
	}

	// A token outlives the browser session, so an open browser is not enough.
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	tok, raw, err := s.store.CreateAPIToken(r.Context(), name, u.ID, role, dedup, exp)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to create API token")
		return
	}

	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "api_token.created",
		ResourceType: "api_token",
		ResourceID:   tok.ID,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
		Details:      map[string]any{"name": tok.Name, "role": string(tok.Role), "scopes": tok.Scopes, "prefix": tok.TokenPrefix},
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"api_token": tok,
		"token":     raw,
	})
}

func (s *Server) handleRevokeAPIToken(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r)
	id := r.PathValue("id")
	if err := s.store.RevokeAPIToken(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Active API token not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to revoke API token")
		return
	}
	s.audit.Record(r.Context(), audit.Entry{
		ActorUserID:  &u.ID,
		ActorEmail:   u.Email,
		ActorType:    "user",
		Action:       "api_token.revoked",
		ResourceType: "api_token",
		ResourceID:   id,
		Outcome:      "success",
		IPAddress:    audit.ClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	w.WriteHeader(http.StatusNoContent)
}

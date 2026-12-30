package enterprise

import (
	"net/http"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func (h *Hub) mountQuotaProfileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/enterprise/api/admin/profiles", h.handleAdminProfiles)
	mux.HandleFunc("/enterprise/api/admin/profiles/", h.handleAdminProfileItem)
}

func (h *Hub) handleAdminProfiles(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	cfg := h.GetConfig()
	_ = h.store.EnsureDefaultQuotaProfile(r.Context(), cfg.Baseline)
	switch r.Method {
	case http.MethodGet:
		list, err := h.store.ListQuotaProfiles(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": redact.Text(err.Error())})
			return
		}
		var poolModels []UpstreamModelMeta
		if h.upstream != nil {
			poolModels, _ = h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
		}
		if len(poolModels) == 0 {
			for _, id := range DefaultBaselinePolicy().DefaultAllowedModels {
				poolModels = append(poolModels, UpstreamModelMeta{ID: id, DisplayName: id, Family: InferModelFamily(id)})
			}
		}
		groups := GroupUpstreamModels(poolModels)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"profiles":     list,
			"pool_models":  poolModels,
			"model_groups": groups,
		})
	case http.MethodPost:
		var in QuotaProfileInput
		if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		h.applyGroupRulesIfPresent(r.Context(), cfg, &in)
		p, err := h.store.CreateQuotaProfile(r.Context(), in)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
			return
		}
		h.syncDefaultProfileToBaseline(r.Context(), p)
		_ = h.audit.Append(r.Context(), sess.Username, "quota_profile_create", p.Name, clientIP, map[string]any{"profile_id": p.ID})
		h.hubLog.Info("quota", "quota profile created", map[string]any{"name": p.Name, "id": p.ID, "models": len(p.AllowedModels)})
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "profile": p})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or POST required"})
	}
}

func (h *Hub) handleAdminProfileItem(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/enterprise/api/admin/profiles/"), "/")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing profile id"})
		return
	}
	switch r.Method {
	case http.MethodPut:
		var in QuotaProfileInput
		if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		h.applyGroupRulesIfPresent(r.Context(), h.GetConfig(), &in)
		p, err := h.store.UpdateQuotaProfile(r.Context(), id, in)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
			return
		}
		h.syncDefaultProfileToBaseline(r.Context(), p)
		_ = h.audit.Append(r.Context(), sess.Username, "quota_profile_update", p.Name, clientIP, map[string]any{"profile_id": p.ID})
		h.hubLog.Info("quota", "quota profile updated", map[string]any{"name": p.Name, "id": p.ID})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": p})
	case http.MethodDelete:
		users, _ := h.store.ListUsers(r.Context())
		if err := h.store.DeleteQuotaProfile(r.Context(), id); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
			return
		}
		for _, u := range users {
			if u != nil && u.QuotaProfileID == id {
				h.tokens.InvalidateUser(u.ID)
			}
		}
		_ = h.audit.Append(r.Context(), sess.Username, "quota_profile_delete", id, clientIP, nil)
		h.hubLog.Info("quota", "quota profile deleted", map[string]any{"id": id})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "PUT or DELETE required"})
	}
}

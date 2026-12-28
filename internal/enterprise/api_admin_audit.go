package enterprise

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func auditCategoryPrefixes(cat string) []string {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case "auth":
		return []string{"admin_login", "admin_lockout", "admin_totp", "user_login", "client_token_login", "ip_cidr_denied"}
	case "users":
		return []string{"user_", "self_password", "self_totp"}
	case "invites":
		return []string{"invite_", "token_", "self_token_"}
	case "quotas":
		return []string{"quota_", "baseline_", "surplus_boost", "reserve_grant"}
	case "upstream":
		return []string{"upstream_account_"}
	case "security":
		return []string{"admin_2fa", "admin_password", "admin_setup", "admin_sessions", "master_key", "config_update"}
	case "proxy":
		return []string{"upstream_proxy", "log_level", "org_name"}
	default:
		return nil
	}
}

func buildAuditWhere(r *http.Request) (string, []any, int, int) {
	q := r.URL.Query()
	var conds []string
	var args []any

	if actor := strings.TrimSpace(q.Get("actor")); actor != "" {
		conds = append(conds, "actor LIKE ?")
		args = append(args, "%"+actor+"%")
	}
	if action := strings.TrimSpace(q.Get("action")); action != "" {
		conds = append(conds, "action = ?")
		args = append(args, action)
	}
	if cat := strings.TrimSpace(q.Get("category")); cat != "" && !strings.EqualFold(cat, "all") {
		if prefs := auditCategoryPrefixes(cat); len(prefs) > 0 {
			orParts := make([]string, 0, len(prefs))
			for _, p := range prefs {
				orParts = append(orParts, "action LIKE ?")
				args = append(args, p+"%")
			}
			conds = append(conds, "("+strings.Join(orParts, " OR ")+")")
		}
	}
	if target := strings.TrimSpace(q.Get("target_user")); target != "" {
		conds = append(conds, "target_user LIKE ?")
		args = append(args, "%"+target+"%")
	}
	if ip := strings.TrimSpace(q.Get("ip")); ip != "" {
		conds = append(conds, "ip LIKE ?")
		args = append(args, "%"+ip+"%")
	}
	if fromS := strings.TrimSpace(q.Get("from")); fromS != "" {
		if t, err := time.Parse(time.RFC3339, fromS); err == nil {
			conds = append(conds, "created_at >= ?")
			args = append(args, t.UTC().Format(time.RFC3339))
		} else if t, err := time.Parse("2006-01-02", fromS); err == nil {
			conds = append(conds, "created_at >= ?")
			args = append(args, t.UTC().Format(time.RFC3339))
		}
	}
	if toS := strings.TrimSpace(q.Get("to")); toS != "" {
		if t, err := time.Parse(time.RFC3339, toS); err == nil {
			conds = append(conds, "created_at <= ?")
			args = append(args, t.UTC().Format(time.RFC3339Nano))
		} else if t, err := time.Parse("2006-01-02", toS); err == nil {
			conds = append(conds, "created_at <= ?")
			args = append(args, t.UTC().Add(24*time.Hour).Format(time.RFC3339Nano))
		}
	}
	if s := strings.TrimSpace(q.Get("q")); s != "" {
		like := "%" + s + "%"
		conds = append(conds, "(actor LIKE ? OR action LIKE ? OR target_user LIKE ? OR detail_json LIKE ? OR ip LIKE ?)")
		args = append(args, like, like, like, like, like)
	}

	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	return where, args, page, limit
}

func (h *Hub) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	where, args, page, limit := buildAuditWhere(r)
	var total int64
	_ = h.store.readerDB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM enterprise_audit_log `+where, args...).Scan(&total)

	offset := (page - 1) * limit
	qArgs := append(append([]any{}, args...), limit, offset)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT id, actor, action, target_user, detail_json, ip, prev_hash, entry_hash, created_at
		FROM enterprise_audit_log `+where+` ORDER BY id DESC LIMIT ? OFFSET ?
	`, qArgs...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "audit_query_failed"})
		return
	}
	defer rows.Close()
	out := make([]AuditEntry, 0, limit)
	for rows.Next() {
		var e AuditEntry
		var ts string
		if rows.Scan(&e.ID, &e.Actor, &e.Action, &e.TargetUser, &e.DetailJSON, &e.IP, &e.PrevHash, &e.EntryHash, &ts) == nil {
			e.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
			out = append(out, e)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total": total, "page": page, "limit": limit, "entries": out})
}

func (h *Hub) handleAdminAuditExport(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	where, args, _, _ := buildAuditWhere(r)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT id, actor, action, target_user, detail_json, ip, created_at
		FROM enterprise_audit_log `+where+` ORDER BY id DESC LIMIT 5000
	`, args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "audit_export_failed"})
		return
	}
	defer rows.Close()

	if format == "json" {
		list := make([]map[string]any, 0, 64)
		for rows.Next() {
			var id int64
			var actor, action, target, detail, ip, ts string
			if rows.Scan(&id, &actor, &action, &target, &detail, &ip, &ts) == nil {
				list = append(list, map[string]any{
					"id": id, "actor": actor, "action": action, "target_user": target,
					"detail_json": detail, "ip": ip, "created_at": ts,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entries": list})
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="enterprise-audit.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "actor", "action", "target_user", "ip", "detail_json", "created_at"})
	for rows.Next() {
		var id int64
		var actor, action, target, detail, ip, ts string
		if rows.Scan(&id, &actor, &action, &target, &detail, &ip, &ts) == nil {
			_ = cw.Write([]string{
				strconv.FormatInt(id, 10), SanitizeCSVCell(actor), SanitizeCSVCell(action),
				SanitizeCSVCell(target), SanitizeCSVCell(ip), SanitizeCSVCell(detail), ts,
			})
		}
	}
	cw.Flush()
}

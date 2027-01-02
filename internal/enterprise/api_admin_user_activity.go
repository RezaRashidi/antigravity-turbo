package enterprise

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func activityGroupEventTypes(group string) []string {
	switch strings.ToLower(strings.TrimSpace(group)) {
	case "logins":
		return []string{"user_login", "client_token_login", "user_login_failed", "user_logout"}
	case "invites":
		return []string{"invite_redeem", "invite_redeem_failed"}
	case "connections":
		return []string{"client_connected", "client_auth_failed", "token_multi_ip_anomaly"}
	case "quota":
		return []string{"user_quota_denied", "user_model_denied"}
	case "account":
		return []string{"password_changed", "totp_enabled", "token_revoked", "user_suspended"}
	default:
		return nil
	}
}

func buildUserActivityWhere(r *http.Request) (string, []any, int, int) {
	q := r.URL.Query()
	var conds []string
	var args []any

	if uid := strings.TrimSpace(q.Get("user_id")); uid != "" {
		conds = append(conds, "user_id = ?")
		args = append(args, uid)
	}
	if uname := strings.TrimSpace(q.Get("username")); uname != "" {
		conds = append(conds, "username LIKE ?")
		args = append(args, "%"+uname+"%")
	}
	if ev := strings.TrimSpace(q.Get("event_type")); ev != "" && !strings.EqualFold(ev, "all") {
		conds = append(conds, "event_type = ?")
		args = append(args, ev)
	}
	grp := strings.ToLower(strings.TrimSpace(q.Get("group")))
	if grp == "failures" {
		conds = append(conds, "status IN ('error','warn')")
	} else if evs := activityGroupEventTypes(grp); len(evs) > 0 {
		ph := make([]string, len(evs))
		for i, e := range evs {
			ph[i] = "?"
			args = append(args, e)
		}
		conds = append(conds, "event_type IN ("+strings.Join(ph, ",")+")")
	}
	if st := strings.ToLower(strings.TrimSpace(q.Get("status"))); st == "ok" || st == "warn" || st == "error" {
		conds = append(conds, "status = ?")
		args = append(args, st)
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
		conds = append(conds, "(username LIKE ? OR event_type LIKE ? OR reason LIKE ? OR ip LIKE ? OR device_info LIKE ? OR token_prefix LIKE ? OR detail_json LIKE ?)")
		args = append(args, like, like, like, like, like, like, like)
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

func (h *Hub) handleAdminUserActivity(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	where, args, page, limit := buildUserActivityWhere(r)
	var total int64
	_ = h.store.readerDB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM enterprise_user_activity_log `+where, args...).Scan(&total)

	offset := (page - 1) * limit
	qArgs := append(append([]any{}, args...), limit, offset)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT id, user_id, username, event_type, status, reason, ip, device_info, token_prefix, user_agent, detail_json, created_at
		FROM enterprise_user_activity_log `+where+` ORDER BY id DESC LIMIT ? OFFSET ?
	`, qArgs...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "user_activity_query_failed"})
		return
	}
	defer rows.Close()

	entries := make([]UserActivityEntry, 0, limit)
	for rows.Next() {
		var e UserActivityEntry
		var ts string
		if rows.Scan(&e.ID, &e.UserID, &e.Username, &e.EventType, &e.Status, &e.Reason, &e.IP, &e.DeviceInfo, &e.TokenPrefix, &e.UserAgent, &e.DetailJSON, &ts) == nil {
			if t, pErr := time.Parse(time.RFC3339Nano, ts); pErr == nil {
				e.CreatedAt = t
			} else {
				e.CreatedAt, _ = time.Parse(time.RFC3339, ts)
			}
			entries = append(entries, e)
		}
	}

	cutoff24 := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	var logins24, connects24, fails24, uniqUsers24, uniqIPs24 int64
	_ = h.store.readerDB.QueryRowContext(r.Context(), `
		SELECT
			COALESCE(SUM(CASE WHEN event_type IN ('user_login','client_token_login','invite_redeem') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'client_connected' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'error' THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT CASE WHEN username != '' THEN username END),
			COUNT(DISTINCT CASE WHEN ip != '' THEN ip END)
		FROM enterprise_user_activity_log
		WHERE created_at >= ?
	`, cutoff24).Scan(&logins24, &connects24, &fails24, &uniqUsers24, &uniqIPs24)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"total":   total,
		"page":    page,
		"limit":   limit,
		"entries": entries,
		"summary": map[string]any{
			"logins_24h":       logins24,
			"connects_24h":     connects24,
			"failures_24h":     fails24,
			"unique_users_24h": uniqUsers24,
			"unique_ips_24h":   uniqIPs24,
		},
	})
}

func (h *Hub) handleAdminUserActivityExport(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	where, args, _, _ := buildUserActivityWhere(r)
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT id, user_id, username, event_type, status, reason, ip, device_info, token_prefix, detail_json, created_at
		FROM enterprise_user_activity_log `+where+` ORDER BY id DESC LIMIT 5000
	`, args...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "user_activity_export_failed"})
		return
	}
	defer rows.Close()

	if format == "json" {
		list := make([]map[string]any, 0, 64)
		for rows.Next() {
			var id int64
			var uid, uname, ev, st, rsn, ip, dev, pfx, det, ts string
			if rows.Scan(&id, &uid, &uname, &ev, &st, &rsn, &ip, &dev, &pfx, &det, &ts) == nil {
				list = append(list, map[string]any{
					"id": id, "user_id": uid, "username": uname, "event_type": ev, "status": st,
					"reason": rsn, "ip": ip, "device_info": dev, "token_prefix": pfx, "detail_json": det, "created_at": ts,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entries": list})
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="enterprise-user-activity.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "username", "event_type", "status", "reason", "ip", "device_info", "token_prefix", "detail_json", "created_at"})
	for rows.Next() {
		var id int64
		var uid, uname, ev, st, rsn, ip, dev, pfx, det, ts string
		if rows.Scan(&id, &uid, &uname, &ev, &st, &rsn, &ip, &dev, &pfx, &det, &ts) == nil {
			_ = cw.Write([]string{
				strconv.FormatInt(id, 10), SanitizeCSVCell(uname), SanitizeCSVCell(ev), SanitizeCSVCell(st),
				SanitizeCSVCell(rsn), SanitizeCSVCell(ip), SanitizeCSVCell(dev), SanitizeCSVCell(pfx), SanitizeCSVCell(det), ts,
			})
		}
	}
	cw.Flush()
}

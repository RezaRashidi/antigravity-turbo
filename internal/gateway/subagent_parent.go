package gateway

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

var (
	reSubagentSenderCascade = regexp.MustCompile(`\[Message\]\s+[^\n]*?\bsender=([0-9a-fA-F]{8}-[0-9a-fA-F-]{8,56})`)
	parentCascadeFieldNames = []string{
		"parentCascadeId", "parent_cascade_id",
		"parentConversationId", "parent_conversation_id",
		"rootConversationId", "root_conversation_id",
		"parentTrajectoryId", "parent_trajectory_id",
	}
	subagentParentMu    sync.Mutex
	subagentParentCache = map[string]subagentParentEntry{}
)

type subagentParentEntry struct {
	parentID string
	checked  time.Time
}

const (
	subagentParentCacheTTL = 30 * time.Second
	subagentParentCacheMax = 256
)

func firstParentFieldRaw(raw []byte, obj *jsonObjectScan) string {
	if obj == nil || !obj.valid {
		return ""
	}
	for _, k := range parentCascadeFieldNames {
		if b, ok := obj.slice(raw, k); ok {
			if s, okStr := rawJSONString(b); okStr && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// extractParentCascadeIDFromRaw extracts a parent conversation ID from subagent headers,
// JSON fields, or the Antigravity [Message] sender=<parentUUID> envelope.
func extractParentCascadeIDFromRaw(r *http.Request, rawBody []byte, top, inner *jsonObjectScan) string {
	if r != nil {
		for _, hdr := range []string{"X-Antigravity-Parent-Cascade-Id", "X-Parent-Cascade-Id", "X-Parent-Conversation-Id"} {
			if v := strings.TrimSpace(r.Header.Get(hdr)); v != "" {
				return v
			}
		}
		q := r.URL.Query()
		for _, k := range parentCascadeFieldNames {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				return v
			}
		}
	}
	for _, scope := range []*jsonObjectScan{top, inner} {
		if scope == nil || !scope.valid {
			continue
		}
		if pid := firstParentFieldRaw(rawBody, scope); pid != "" {
			return pid
		}
		if metaSpan, ok := scope.fields["metadata"]; ok && metaSpan.end-metaSpan.start > 2 {
			if metaObj, okMeta := scanJSONObject(rawBody, metaSpan.start, metaSpan.end); okMeta {
				if pid := firstParentFieldRaw(rawBody, &metaObj); pid != "" {
					return pid
				}
			}
		}
	}
	if len(rawBody) > 0 {
		if m := reSubagentSenderCascade.FindSubmatch(rawBody); len(m) == 2 {
			return strings.TrimSpace(string(m[1]))
		}
	}
	return ""
}

func lookupExplicitBinding(store *accounts.CachedStore, cid string) (*accounts.RawAccountRecord, string, bool) {
	cid = strings.TrimSpace(cid)
	if store == nil || cid == "" || store.Bindings == nil {
		return nil, "", false
	}
	rawB, ok := store.Bindings[cid]
	if !ok {
		return nil, "", false
	}
	var chosenEmail string
	switch v := rawB.(type) {
	case string:
		chosenEmail = strings.TrimSpace(v)
	case map[string]any:
		chosenEmail, _ = v["email"].(string)
		chosenEmail = strings.TrimSpace(chosenEmail)
	}
	if chosenEmail == "" {
		return nil, "", false
	}
	if rec, okRec := store.ByID[strings.ToLower(chosenEmail)]; okRec && rec != nil {
		return rec, rec.Email, true
	}
	return nil, "", false
}

func isSafeSubagentFileID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`) && len(id) <= 128
}

func (d *DaemonServer) lookupParentCascadeID(subID string, store *accounts.CachedStore) string {
	subID = strings.TrimSpace(subID)
	if !isSafeSubagentFileID(subID) {
		return ""
	}
	if d != nil && d.usageStore != nil {
		if p := d.usageStore.ParentCascadeID(subID); p != "" && p != subID {
			return p
		}
	}
	now := time.Now()
	subagentParentMu.Lock()
	if ent, ok := subagentParentCache[subID]; ok && now.Sub(ent.checked) < subagentParentCacheTTL {
		subagentParentMu.Unlock()
		return ent.parentID
	}
	subagentParentMu.Unlock()

	found := ""
	if store != nil && len(store.Bindings) > 0 {
		brainDir := filepath.Join(paths.HomeDir(), ".gemini", "antigravity", "brain")
		for cid := range store.Bindings {
			if strings.HasPrefix(cid, "__") || cid == "default" || cid == subID || !isSafeSubagentFileID(cid) {
				continue
			}
			marker := filepath.Join(brainDir, cid, ".system_generated", "subagents", subID+".json")
			if _, err := os.Stat(marker); err == nil {
				found = cid
				break
			}
		}
	}

	subagentParentMu.Lock()
	if len(subagentParentCache) >= subagentParentCacheMax {
		clear(subagentParentCache)
	}
	subagentParentCache[subID] = subagentParentEntry{parentID: found, checked: now}
	subagentParentMu.Unlock()
	return found
}

// resolveAccountForCascadeOrParent resolves the account for a CloudCode request while preserving:
//  1. Explicit parent-conversation inheritance for child subagents (headers/sender=/brain metadata).
//  2. Cross-provider Enterprise isolation against heuristic prompt-body UUID scans.
func (d *DaemonServer) resolveAccountForCascadeOrParent(
	store *accounts.CachedStore,
	cascadeID, parentCascadeID, clientTarget string,
	fromBodyScan bool,
) (*accounts.RawAccountRecord, string) {
	if store == nil {
		return nil, ""
	}
	activeRec, activeEmail := store.ResolveAccountForCascade("", clientTarget)

	// Explicit parent binding always beats a heuristic prompt-body scan.
	if fromBodyScan && parentCascadeID != "" {
		if rec, em, ok := lookupExplicitBinding(store, parentCascadeID); ok {
			if activeRec != nil && activeRec.Provider == "enterprise_hub" && rec.Provider != "enterprise_hub" {
				return activeRec, activeEmail
			}
			return rec, em
		}
	}

	if cascadeID != "" {
		if rec, em, ok := lookupExplicitBinding(store, cascadeID); ok {
			// Strict Cross-Provider Isolation: while enterprise_hub is active, neither heuristic body scans
			// nor historical Google/non-enterprise chat bindings may hijack requests away from Enterprise Hub.
			if activeRec != nil && activeRec.Provider == "enterprise_hub" && rec.Provider != "enterprise_hub" {
				return activeRec, activeEmail
			}
			return rec, em
		}
	}

	// Unbound child subagent: walk up explicit parentCascadeID and on-disk subagent parent links.
	seen := map[string]bool{}
	if cascadeID != "" {
		seen[cascadeID] = true
	}
	cur := strings.TrimSpace(parentCascadeID)
	if cur == "" && cascadeID != "" {
		cur = d.lookupParentCascadeID(cascadeID, store)
	}
	for depth := 0; depth < 8 && cur != ""; depth++ {
		if seen[cur] {
			break
		}
		seen[cur] = true
		if rec, em, ok := lookupExplicitBinding(store, cur); ok {
			if activeRec != nil && activeRec.Provider == "enterprise_hub" && rec.Provider != "enterprise_hub" {
				return activeRec, activeEmail
			}
			return rec, em
		}
		cur = d.lookupParentCascadeID(cur, store)
	}

	return activeRec, activeEmail
}

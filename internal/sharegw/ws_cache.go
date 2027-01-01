package sharegw

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const (
	wsCacheMinBytes          = 4096
	wsCacheCanonicalMaxBytes = 256 * 1024
	wsCacheMaxTracked        = 256
	wsCacheCancelRetention   = 30 * time.Second
)

// hashWSCachePayload computes a 96-bit SHA-256 hex digest. For medium payloads
// (4KB..256KB, e.g. GetMendelFlags), JSON keys and random protojson whitespace are
// canonicalized before hashing so map key reordering never causes false misses;
// the original untouched bytes from language_server are still forwarded on misses.
func hashWSCachePayload(raw []byte) string {
	target := raw
	if len(raw) <= wsCacheCanonicalMaxBytes {
		var parsed any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&parsed); err == nil {
			if canon, mErr := json.Marshal(parsed); mErr == nil {
				target = canon
			}
		}
	}
	sum := sha256.Sum256(target)
	return hex.EncodeToString(sum[:12])
}

// wsServerCache accelerates Server Mode /connect-websocket streams by dropping
// post-cancel upstream data frames and replacing unchanged multi-MB catalog
// responses with an ~85-byte SHA-256 cache-hit envelope when the client already
// holds the verified payload in IndexedDB.
type wsServerCache struct {
	mu       sync.Mutex
	canceled map[string]time.Time
	wantHash map[string]string
}

func newWSServerCache() *wsServerCache {
	return &wsServerCache{
		canceled: make(map[string]time.Time),
		wantHash: make(map[string]string),
	}
}

// InspectClientFrame records cancel intents and strips the client-only
// _agyCacheHash hint before forwarding the original start frame to language_server.
func (c *wsServerCache) InspectClientFrame(payload []byte) []byte {
	if c == nil || len(payload) == 0 {
		return payload
	}
	hasHint := bytes.Contains(payload, []byte("_agyCacheHash"))
	hasCancel := bytes.Contains(payload, []byte(`"cancel"`))
	if !hasHint && !hasCancel {
		return payload
	}
	var msg map[string]any
	if json.Unmarshal(payload, &msg) != nil || msg == nil {
		return payload
	}
	sid, _ := msg["streamId"].(string)
	sid = strings.TrimSpace(sid)
	tp, _ := msg["type"].(string)
	if tp == "cancel" && sid != "" {
		c.mu.Lock()
		c.canceled[sid] = time.Now()
		delete(c.wantHash, sid)
		if len(c.canceled) > wsCacheMaxTracked {
			c.pruneCanceledLocked(time.Now())
		}
		c.mu.Unlock()
		return payload
	}
	if _, ok := msg["_agyCacheHash"]; !ok {
		return payload
	}
	clientHash, _ := msg["_agyCacheHash"].(string)
	clientHash = strings.TrimSpace(clientHash)
	if len(clientHash) > 64 {
		clientHash = clientHash[:64]
	}
	delete(msg, "_agyCacheHash")
	if tp == "start" && sid != "" {
		c.mu.Lock()
		delete(c.canceled, sid)
		if len(c.wantHash) >= wsCacheMaxTracked {
			c.wantHash = make(map[string]string, 16)
		}
		c.wantHash[sid] = clientHash
		c.mu.Unlock()
	}
	if clean, err := json.Marshal(msg); err == nil {
		return clean
	}
	return payload
}

// TransformUpstreamFrame inspects a Server Mode upstream TextMessage from language_server.
// Returns (metaOrHitFrame, forwardDataFrame, drop):
//   - drop == true: post-cancel data frame, discard completely.
//   - metaOrHitFrame != nil && forwardDataFrame == nil: cache hit (~85B agy_cache_hit replaces multi-MB payload).
//   - metaOrHitFrame != nil && forwardDataFrame != nil: cache miss (send ~85B agy_cache_meta then untouched payload).
//   - metaOrHitFrame == nil && forwardDataFrame != nil: pass through untouched.
func (c *wsServerCache) TransformUpstreamFrame(payload []byte) ([]byte, []byte, bool) {
	if c == nil || len(payload) == 0 {
		return nil, payload, false
	}
	c.mu.Lock()
	empty := len(c.canceled) == 0 && len(c.wantHash) == 0
	c.mu.Unlock()
	if empty {
		return nil, payload, false
	}
	var env struct {
		StreamID string          `json:"streamId"`
		Type     string          `json:"type"`
		Payload  json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(payload, &env) != nil || env.StreamID == "" {
		return nil, payload, false
	}
	switch env.Type {
	case "end", "error":
		c.mu.Lock()
		delete(c.wantHash, env.StreamID)
		delete(c.canceled, env.StreamID)
		c.mu.Unlock()
		return nil, payload, false
	case "data":
		c.mu.Lock()
		if c.isCanceledLocked(env.StreamID) {
			c.mu.Unlock()
			return nil, nil, true
		}
		clientHash, tracked := c.wantHash[env.StreamID]
		c.mu.Unlock()
		if !tracked || len(env.Payload) < wsCacheMinBytes {
			return nil, payload, false
		}
		h := hashWSCachePayload(env.Payload)
		c.mu.Lock()
		if c.isCanceledLocked(env.StreamID) {
			c.mu.Unlock()
			return nil, nil, true
		}
		if _, stillTracked := c.wantHash[env.StreamID]; stillTracked {
			c.wantHash[env.StreamID] = h
		}
		c.mu.Unlock()
		if clientHash != "" && clientHash != "miss" && clientHash == h {
			hit, err := json.Marshal(map[string]string{
				"streamId": env.StreamID,
				"type":     "agy_cache_hit",
				"hash":     h,
			})
			if err == nil {
				return hit, nil, false
			}
		}
		meta, err := json.Marshal(map[string]string{
			"streamId": env.StreamID,
			"type":     "agy_cache_meta",
			"hash":     h,
		})
		if err == nil {
			return meta, payload, false
		}
	}
	return nil, payload, false
}

func (c *wsServerCache) isCanceledLocked(sid string) bool {
	at, ok := c.canceled[sid]
	if !ok {
		return false
	}
	if time.Since(at) > wsCacheCancelRetention {
		delete(c.canceled, sid)
		return false
	}
	return true
}

func (c *wsServerCache) pruneCanceledLocked(now time.Time) {
	for sid, at := range c.canceled {
		if now.Sub(at) > wsCacheCancelRetention {
			delete(c.canceled, sid)
		}
	}
}

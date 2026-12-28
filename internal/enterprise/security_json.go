package enterprise

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type keyStackPoolItem struct {
	frames [maxJSONDepth + 1]map[string]struct{}
}

var jsonKeyStackPool = sync.Pool{
	New: func() any {
		item := &keyStackPoolItem{}
		for i := range item.frames {
			item.frames[i] = make(map[string]struct{}, 16)
		}
		return item
	},
}

// DecodeStrictJSON reads a bounded JSON body with a 30s Slowloris read deadline, strict Content-Type,
// and unknown-field rejection.
func DecodeStrictJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if ct == "" || !strings.HasPrefix(ct, "application/json") {
		return fmt.Errorf("%w: Content-Type must be application/json", ErrInvalidInput)
	}
	if w != nil {
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("%w: trailing JSON data rejected", ErrInvalidInput)
	}
	return nil
}

// ValidateStrictJSONZeroTree validates RFC 8259 syntax, max nesting depth (<= 32), and rejects duplicate
// object keys at every depth in a single streaming pass WITHOUT allocating a map[string]any AST.
func ValidateStrictJSONZeroTree(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: JSON object required", ErrInvalidInput)
	}
	if !json.Valid(trimmed) {
		return fmt.Errorf("%w: malformed JSON syntax", ErrInvalidInput)
	}
	stackItem := jsonKeyStackPool.Get().(*keyStackPoolItem)
	defer func() {
		for i := range stackItem.frames {
			clear(stackItem.frames[i])
		}
		jsonKeyStackPool.Put(stackItem)
	}()

	type containerKind uint8
	const (
		cObj containerKind = 1
		cArr containerKind = 2
	)
	var kinds [maxJSONDepth + 1]containerKind
	var expectKey [maxJSONDepth + 1]bool
	depth := 0
	n := len(trimmed)
	i := 0

	skipWS := func() {
		for i < n && (trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\r' || trimmed[i] == '\n') {
			i++
		}
	}

	readStringBounds := func() (start, end int, hasEscape bool, ok bool) {
		if i >= n || trimmed[i] != '"' {
			return 0, 0, false, false
		}
		start = i
		i++
		for i < n {
			c := trimmed[i]
			if c == '\\' {
				hasEscape = true
				i += 2
				continue
			}
			if c == '"' {
				end = i + 1
				i = end
				return start, end, hasEscape, true
			}
			i++
		}
		return 0, 0, false, false
	}

	for i < n {
		skipWS()
		if i >= n {
			break
		}
		c := trimmed[i]
		switch c {
		case '{':
			depth++
			if depth > maxJSONDepth {
				return fmt.Errorf("%w: JSON nesting exceeds limit", ErrInvalidInput)
			}
			kinds[depth] = cObj
			expectKey[depth] = true
			clear(stackItem.frames[depth])
			i++
		case '[':
			depth++
			if depth > maxJSONDepth {
				return fmt.Errorf("%w: JSON nesting exceeds limit", ErrInvalidInput)
			}
			kinds[depth] = cArr
			expectKey[depth] = false
			i++
		case '}':
			if depth > 0 {
				clear(stackItem.frames[depth])
				depth--
			}
			i++
		case ']':
			if depth > 0 {
				depth--
			}
			i++
		case ',':
			if depth > 0 && kinds[depth] == cObj {
				expectKey[depth] = true
			}
			i++
		case ':':
			if depth > 0 && kinds[depth] == cObj {
				expectKey[depth] = false
			}
			i++
		case '"':
			s, e, hasEsc, ok := readStringBounds()
			if !ok {
				return fmt.Errorf("%w: unterminated string", ErrInvalidInput)
			}
			if depth > 0 && kinds[depth] == cObj && expectKey[depth] {
				var key string
				if hasEsc {
					if uErr := json.Unmarshal(trimmed[s:e], &key); uErr != nil {
						return fmt.Errorf("%w: invalid key escape", ErrInvalidInput)
					}
				} else {
					key = string(trimmed[s+1 : e-1])
				}
				if _, dup := stackItem.frames[depth][key]; dup {
					return fmt.Errorf("%w: duplicate key %q", ErrDuplicateJSONKey, key)
				}
				stackItem.frames[depth][key] = struct{}{}
				expectKey[depth] = false
			}
		default:
			// Skip primitive token (number, true, false, null) already validated by json.Valid.
			for i < n {
				ch := trimmed[i]
				if ch == ',' || ch == '}' || ch == ']' || ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
					break
				}
				i++
			}
		}
	}
	return nil
}

// ParseCanonicalJSONStrict validates raw JSON with zero-tree duplicate-key & depth checks, then decodes
// into a canonical map (preserved for legacy callers and benchmarks).
func ParseCanonicalJSONStrict(raw []byte) (map[string]any, error) {
	if err := ValidateStrictJSONZeroTree(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	if out == nil {
		return nil, fmt.Errorf("%w: JSON object required", ErrInvalidInput)
	}
	_ = strconv.IntSize
	return out, nil
}

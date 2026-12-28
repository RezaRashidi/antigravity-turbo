package enterprise

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

const (
	hubLogRingMax  = 1000
	hubLogMaxBytes = 5 << 20 // 5 MiB per rotated log file
)

// LogEntry is one structured, auto-redacted diagnostic log line stored in memory and enterprise.log.
type LogEntry struct {
	Seq      uint64         `json:"seq"`
	Time     string         `json:"time"`
	Level    string         `json:"level"`
	Category string         `json:"category"`
	Message  string         `json:"message"`
	Fields   map[string]any `json:"fields,omitempty"`
}

// HubLogger provides thread-safe, auto-redacted structured logging to an in-memory ring buffer,
// a rotating 0600 file (<DataDir>/enterprise.log), and stderr for systemd/journalctl visibility.
type HubLogger struct {
	mu       sync.Mutex
	filePath string
	file     *os.File
	fileSize int64
	ring     []LogEntry
	seq      atomic.Uint64
	level    atomic.Int32
}

func parseLogLevel(lvl string) int32 {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return 0
	case "warn", "warning":
		return 2
	case "error":
		return 3
	default:
		return 1 // info
	}
}

func logLevelString(v int32) string {
	switch v {
	case 0:
		return "debug"
	case 2:
		return "warn"
	case 3:
		return "error"
	default:
		return "info"
	}
}

// NewHubLogger opens a rotating 0600 log file in dataDir (when non-empty) and initializes the ring buffer.
func NewHubLogger(dataDir, level string) *HubLogger {
	hl := &HubLogger{
		ring: make([]LogEntry, 0, 256),
	}
	hl.level.Store(parseLogLevel(level))
	if strings.TrimSpace(dataDir) != "" {
		_ = os.MkdirAll(dataDir, 0o700)
		fp := filepath.Join(dataDir, "enterprise.log")
		hl.filePath = fp
		if f, err := os.OpenFile(fp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			hl.file = f
			if st, sErr := f.Stat(); sErr == nil {
				hl.fileSize = st.Size()
			}
		}
	}
	return hl
}

// SetLevel changes the minimum emitted log level live ("debug", "info", "warn", "error").
func (l *HubLogger) SetLevel(lvl string) string {
	if l == nil {
		return "info"
	}
	v := parseLogLevel(lvl)
	l.level.Store(v)
	return logLevelString(v)
}

// GetLevel returns the active log level name.
func (l *HubLogger) GetLevel() string {
	if l == nil {
		return "info"
	}
	return logLevelString(l.level.Load())
}

// FilePath returns the active log file path on disk.
func (l *HubLogger) FilePath() string {
	if l == nil {
		return ""
	}
	return l.filePath
}

// Close flushes and closes the underlying log file handle.
func (l *HubLogger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		err := l.file.Close()
		l.file = nil
		return err
	}
	return nil
}

// Debug logs a debug-level diagnostic entry.
func (l *HubLogger) Debug(category, msg string, fields map[string]any) {
	l.log(0, category, msg, fields)
}

// Info logs an info-level entry.
func (l *HubLogger) Info(category, msg string, fields map[string]any) {
	l.log(1, category, msg, fields)
}

// Warn logs a warning-level entry.
func (l *HubLogger) Warn(category, msg string, fields map[string]any) {
	l.log(2, category, msg, fields)
}

// Error logs an error-level entry.
func (l *HubLogger) Error(category, msg string, fields map[string]any) {
	l.log(3, category, msg, fields)
}

func sanitizeLogValue(v any, depth int) any {
	if depth > 4 || v == nil {
		return v
	}
	switch tv := v.(type) {
	case string:
		return redact.Text(tv)
	case error:
		return redact.Text(tv.Error())
	case map[string]any:
		return sanitizeLogFieldsDepth(tv, depth+1)
	case []string:
		out := make([]string, len(tv))
		for i, s := range tv {
			out[i] = redact.Text(s)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = sanitizeLogValue(item, depth+1)
		}
		return out
	default:
		return v
	}
}

func sanitizeLogFields(in map[string]any) map[string]any {
	return sanitizeLogFieldsDepth(in, 0)
}

func sanitizeLogFieldsDepth(in map[string]any, depth int) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "cookie") || strings.Contains(lk, "authorization") || strings.Contains(lk, "apikey") || strings.Contains(lk, "api_key") {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = sanitizeLogValue(v, depth)
	}
	return out
}

func (l *HubLogger) log(lvl int32, category, msg string, fields map[string]any) {
	if l == nil || lvl < l.level.Load() {
		return
	}
	cat := strings.TrimSpace(category)
	if cat == "" {
		cat = "system"
	}
	entry := LogEntry{
		Seq:      l.seq.Add(1),
		Time:     time.Now().UTC().Format(time.RFC3339Nano),
		Level:    logLevelString(lvl),
		Category: cat,
		Message:  redact.Text(msg),
		Fields:   sanitizeLogFields(fields),
	}
	lineBytes, _ := json.Marshal(entry)
	lineBytes = []byte(redact.Text(string(lineBytes)))

	l.mu.Lock()
	if len(l.ring) >= hubLogRingMax {
		copy(l.ring, l.ring[1:])
		l.ring[len(l.ring)-1] = entry
	} else {
		l.ring = append(l.ring, entry)
	}
	if l.file != nil {
		if l.fileSize+int64(len(lineBytes))+1 > hubLogMaxBytes {
			l.rotateLocked()
		}
		if l.file != nil {
			n, _ := l.file.Write(append(lineBytes, '\n'))
			l.fileSize += int64(n)
		}
	}
	l.mu.Unlock()

	if os.Getenv("ANTIGRAVITY_TEST") != "1" {
		fmt.Fprintf(os.Stderr, "[enterprise] %s\n", string(lineBytes))
	}
}

func (l *HubLogger) rotateLocked() {
	if l.file == nil || l.filePath == "" {
		return
	}
	_ = l.file.Close()
	l.file = nil
	// Remove previous backup first so os.Rename succeeds on Windows NTFS as well as Linux.
	_ = os.Remove(l.filePath + ".1")
	_ = os.Rename(l.filePath, l.filePath+".1")
	if f, err := os.OpenFile(l.filePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		l.file = f
		l.fileSize = 0
	}
}

// Query returns matching log entries ordered newest-first.
func (l *HubLogger) Query(level, category, search string, limit int) []LogEntry {
	if l == nil {
		return []LogEntry{}
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	lvlFilter := strings.ToLower(strings.TrimSpace(level))
	catFilter := strings.ToLower(strings.TrimSpace(category))
	qFilter := strings.ToLower(strings.TrimSpace(search))

	l.mu.Lock()
	snap := make([]LogEntry, len(l.ring))
	copy(snap, l.ring)
	l.mu.Unlock()

	out := make([]LogEntry, 0, min(limit, len(snap)))
	for i := len(snap) - 1; i >= 0 && len(out) < limit; i-- {
		e := snap[i]
		if lvlFilter != "" && lvlFilter != "all" && e.Level != lvlFilter {
			continue
		}
		if catFilter != "" && catFilter != "all" && strings.ToLower(e.Category) != catFilter {
			continue
		}
		if qFilter != "" {
			hay := strings.ToLower(e.Message + " " + e.Category)
			if len(e.Fields) > 0 {
				if fb, err := json.Marshal(e.Fields); err == nil {
					hay += " " + strings.ToLower(string(fb))
				}
			}
			if !strings.Contains(hay, qFilter) {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// Clear empties the in-memory ring buffer (preserving the on-disk log file).
func (l *HubLogger) Clear() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.ring = l.ring[:0]
	l.mu.Unlock()
}

// ExportText renders up to limit recent entries as human-readable redacted text.
func (l *HubLogger) ExportText(limit int) string {
	entries := l.Query("all", "all", "", limit)
	var sb strings.Builder
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		sb.WriteString(e.Time)
		sb.WriteString(" [")
		sb.WriteString(strings.ToUpper(e.Level))
		sb.WriteString("] [")
		sb.WriteString(e.Category)
		sb.WriteString("] ")
		sb.WriteString(e.Message)
		if len(e.Fields) > 0 {
			if fb, err := json.Marshal(e.Fields); err == nil {
				sb.WriteByte(' ')
				sb.Write(fb)
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

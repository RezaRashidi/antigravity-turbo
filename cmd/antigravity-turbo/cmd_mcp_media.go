package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/media"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/spf13/cobra"
)

func newMCPMediaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp-media",
		Short: "Run stdio MCP server exposing enabled Media & Voice Studio models (TTS, Music, Image)",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMCPMediaStdio(os.Stdin, os.Stdout)
		},
	}
}

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func runMCPMediaStdio(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req mcpRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		// Notifications have no id.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := handleMCPMediaRPC(req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func handleMCPMediaRPC(req mcpRPCRequest) map[string]any {
	switch req.Method {
	case "initialize":
		return mcpResult(req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "antigravity-media", "version": "1.0.0"},
		})
	case "ping":
		return mcpResult(req.ID, map[string]any{})
	case "tools/list":
		return mcpResult(req.ID, map[string]any{"tools": buildMCPMediaTools()})
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return mcpError(req.ID, -32602, "invalid tool params: "+err.Error())
		}
		txt, isErr := callMCPMediaTool(params.Name, params.Arguments)
		return mcpResult(req.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": txt}},
			"isError": isErr,
		})
	default:
		return mcpError(req.ID, -32601, "method not found: "+req.Method)
	}
}

func mcpResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func mcpError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}}
}

func enabledModelIDs(sec media.SectionConfig) string {
	var ids []string
	for _, m := range sec.Models {
		if m.Enabled {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

func buildMCPMediaTools() []map[string]any {
	cfg := media.DefaultStore().LoadConfig()
	tools := []map[string]any{
		{
			"name":        "list_media_models",
			"description": "Always call first to inspect live enabled sections, models, defaults, load-balancing strategy, per-key observed tier, and per-model cooldown/quota status.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
	if sec, ok := cfg.Sections[media.SectionTTS]; ok && sec.Enabled {
		tools = append(tools, map[string]any{
			"name":        "generate_speech",
			"description": fmt.Sprintf("Generate speech audio (.wav) from text. Active default: %s. Enabled models: %s. Check list_media_models for live key/model availability.", sec.DefaultModel, enabledModelIDs(sec)),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text":       map[string]any{"type": "string", "description": "Text to synthesize into speech."},
					"model":      map[string]any{"type": "string", "description": "Optional enabled TTS model ID from list_media_models."},
					"voice":      map[string]any{"type": "string", "description": "Optional voice name from list_media_models."},
					"style":      map[string]any{"type": "string", "description": "Optional style/tone instruction."},
					"session_id": map[string]any{"type": "string", "description": "Optional session ID for sticky_session load balancing."},
					"output_dir": map[string]any{"type": "string", "description": "Optional absolute output directory (defaults to ~/.config/antigravity/media_outputs)."},
					"filename":   map[string]any{"type": "string", "description": "Optional output filename."},
				},
				"required": []string{"text"},
			},
		})
	}
	if sec, ok := cfg.Sections[media.SectionMusic]; ok && sec.Enabled {
		tools = append(tools, map[string]any{
			"name":        "generate_music",
			"description": fmt.Sprintf("Generate music audio using configured live music models (v1beta). Active default: %s. Enabled models: %s. Availability & plan tier are determined dynamically by the configured keys — check list_media_models.", sec.DefaultModel, enabledModelIDs(sec)),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt":     map[string]any{"type": "string", "description": "Music description (genre, mood, tempo, lyrics, structure)."},
					"model":      map[string]any{"type": "string", "description": "Optional enabled music model ID from list_media_models."},
					"session_id": map[string]any{"type": "string", "description": "Optional session ID for sticky_session multi-turn edits."},
					"output_dir": map[string]any{"type": "string", "description": "Optional absolute output directory."},
					"filename":   map[string]any{"type": "string", "description": "Optional output filename."},
				},
				"required": []string{"prompt"},
			},
		})
	}
	if sec, ok := cfg.Sections[media.SectionImage]; ok && sec.Enabled {
		tools = append(tools, map[string]any{
			"name":        "generate_image",
			"description": fmt.Sprintf("Generate an image using configured live image models. Active default: %s. Enabled models: %s. Availability & plan tier are determined dynamically by the configured keys — check list_media_models.", sec.DefaultModel, enabledModelIDs(sec)),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt":       map[string]any{"type": "string", "description": "Image description."},
					"model":        map[string]any{"type": "string", "description": "Optional enabled image model ID from list_media_models."},
					"aspect_ratio": map[string]any{"type": "string", "description": "Optional aspect ratio (e.g. 1:1, 16:9, 9:16)."},
					"session_id":   map[string]any{"type": "string", "description": "Optional session ID for sticky_session load balancing."},
					"output_dir":   map[string]any{"type": "string", "description": "Optional absolute output directory."},
					"filename":     map[string]any{"type": "string", "description": "Optional output filename."},
				},
				"required": []string{"prompt"},
			},
		})
	}
	return tools
}

func readDaemonSessionToken() (port int, token string) {
	port = 41999
	raw, err := os.ReadFile(filepath.Join(paths.ConfigDir(), "router_session.json"))
	if err != nil {
		return port, ""
	}
	var doc struct {
		Port  int    `json:"port"`
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		if doc.Port > 0 {
			port = doc.Port
		}
		token = strings.TrimSpace(doc.Token)
	}
	return port, token
}

func callDaemonMedia(method, path string, body any) ([]byte, int, error) {
	port, tok := readDaemonSessionToken()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(b)
	}
	urlStr := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	req, err := http.NewRequest(method, urlStr, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("X-Agy-Session-Token", tok)
	}
	cli := &http.Client{Timeout: 95 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 45<<20))
	return raw, resp.StatusCode, nil
}

func callMCPMediaTool(name string, args map[string]any) (string, bool) {
	if args == nil {
		args = map[string]any{}
	}
	if name == "list_media_models" {
		raw, status, err := callDaemonMedia(http.MethodGet, "/api/media/config", nil)
		if err != nil || status >= 400 {
			// Fallback to direct store read when daemon is offline.
			cfg := media.DefaultStore().LoadConfig()
			b, _ := json.MarshalIndent(map[string]any{
				"lb_strategy": cfg.LBStrategy,
				"sections":    cfg.Sections,
				"voices":      media.PrebuiltVoices,
				"keys_count":  len(cfg.Keys),
			}, "", "  ")
			return string(b), false
		}
		return string(raw), false
	}

	section := ""
	endpoint := ""
	switch name {
	case "generate_speech":
		section, endpoint = media.SectionTTS, "/api/media/tts/generate"
	case "generate_music":
		section, endpoint = media.SectionMusic, "/api/media/music/generate"
	case "generate_image":
		section, endpoint = media.SectionImage, "/api/media/image/generate"
	default:
		return "unknown tool: " + name, true
	}

	outDir, _ := args["output_dir"].(string)
	if strings.TrimSpace(outDir) == "" {
		outDir = filepath.Join(paths.ConfigDir(), "media_outputs")
	}
	args["output_dir"] = outDir
	args["section"] = section

	raw, status, err := callDaemonMedia(http.MethodPost, endpoint, args)
	if err != nil {
		return "daemon unreachable: " + err.Error(), true
	}
	var doc struct {
		OK     bool                 `json:"ok"`
		Error  string               `json:"error"`
		Result media.GenerateResult `json:"result"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return fmt.Sprintf("HTTP %d: invalid daemon response", status), true
	}
	if !doc.OK {
		return doc.Error, true
	}
	// Omit huge base64 data when returning to agent context.
	doc.Result.DataB64 = ""
	out, _ := json.MarshalIndent(doc.Result, "", "  ")
	return string(out), false
}

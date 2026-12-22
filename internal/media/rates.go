package media

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strconv"
	"strings"
)

var (
	reSampleRate = regexp.MustCompile(`(?i)rate=(\d+)`)
	reMediaTTS   = regexp.MustCompile(`(?i)-tts\b`)
	reMediaMusic = regexp.MustCompile(`(?i)^lyria-|\blyria\b`)
	reMediaImage = regexp.MustCompile(`(?i)-image\b|\bimagen\b|nano-banana|dall-e|gpt-image`)
)

// EstimateCostUSDForModel returns an approximate local USD cost estimate,
// preferring explicit per-model overrides from media_voice.json before fallback heuristics.
func EstimateCostUSDForModel(entry ModelEntry, section, model string, inTokens, outTokens int64, audioSec float64) float64 {
	if entry.PricePerCall > 0 {
		return entry.PricePerCall
	}
	if entry.InPer1M > 0 || entry.OutPer1M > 0 || entry.AudioSecRate > 0 {
		return (float64(inTokens)/1_000_000.0)*entry.InPer1M +
			(float64(outTokens)/1_000_000.0)*entry.OutPer1M +
			audioSec*entry.AudioSecRate
	}
	return EstimateCostUSD(section, model, inTokens, outTokens, audioSec)
}

// EstimateCostUSD returns a fallback local USD cost estimate when no per-model rate override is configured.
// Authoritative balances live in provider billing consoles; plan/price changes can be overridden per model in config.
func EstimateCostUSD(section, model string, inTokens, outTokens int64, audioSec float64) float64 {
	low := strings.ToLower(strings.TrimSpace(model))
	switch section {
	case SectionMusic:
		if strings.Contains(low, "lyria-4") {
			return 0.10
		}
		if strings.Contains(low, "lyria-3.5") || strings.Contains(low, "lyria-3-pro") {
			return 0.08
		}
		return 0.04
	case SectionImage:
		if outTokens > 0 {
			return (float64(outTokens)/1_000_000.0)*120.0 + (float64(inTokens)/1_000_000.0)*0.50
		}
		return 0.134 + (float64(inTokens)/1_000_000.0)*0.50
	case SectionTTS:
		inCost := (float64(inTokens) / 1_000_000.0) * 0.50
		if outTokens > 0 {
			return inCost + (float64(outTokens)/1_000_000.0)*10.0
		}
		// Official docs approximate ~25 audio tokens/sec (~$10 / 1M audio tokens on Flash TTS).
		estOut := audioSec * 25.0
		return inCost + (estOut/1_000_000.0)*10.0
	default:
		return 0
	}
}

// ClassifyDiscoveredModel categorizes a raw Gemini/OpenAI model ID into "tts", "music", "image", or "".
func ClassifyDiscoveredModel(modelID string) string {
	id := strings.TrimPrefix(strings.TrimSpace(modelID), "models/")
	if id == "" {
		return ""
	}
	if strings.Contains(strings.ToLower(id), "realtime-exp") {
		return "" // retired per official docs
	}
	if reMediaTTS.MatchString(id) {
		return SectionTTS
	}
	if reMediaMusic.MatchString(id) {
		return SectionMusic
	}
	if reMediaImage.MatchString(id) {
		return SectionImage
	}
	return ""
}

// ParsePCMSampleRate extracts sample rate from MIME types like "audio/L16;codec=pcm;rate=24000".
func ParsePCMSampleRate(mimeType string) int {
	if m := reSampleRate.FindStringSubmatch(mimeType); len(m) == 2 {
		if r, err := strconv.Atoi(m[1]); err == nil && r >= 8000 && r <= 96000 {
			return r
		}
	}
	return 24000
}

// WrapPCM16ToWAV wraps little-endian 16-bit mono PCM bytes with a standard 44-byte RIFF/WAVE header.
func WrapPCM16ToWAV(pcm []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	if channels <= 0 {
		channels = 1
	}
	const bitsPerSample = 16
	byteRate := uint32(sampleRate * channels * bitsPerSample / 8)
	blockAlign := uint16(channels * bitsPerSample / 8)
	dataLen := uint32(len(pcm))

	var buf bytes.Buffer
	buf.Grow(44 + len(pcm))
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36)+dataLen)
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, byteRate)
	_ = binary.Write(&buf, binary.LittleEndian, blockAlign)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(bitsPerSample))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, dataLen)
	buf.Write(pcm)
	return buf.Bytes()
}

// DiscoveredModelMeta holds live model metadata returned by provider /models discovery.
type DiscoveredModelMeta struct {
	ID          string
	DisplayName string
	Description string
	Methods     []string
}

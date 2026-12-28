package enterprise

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// GenerateBearerToken returns a cryptographically random 256-bit agy_ent_ token and its 12-char display prefix.
func GenerateBearerToken() (rawToken, prefix string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	defer clear(buf)
	rawToken = TokenPrefix + base64.RawURLEncoding.EncodeToString(buf)
	prefix = rawToken[:len(TokenPrefix)+4]
	return rawToken, prefix, nil
}

// GenerateRandomHex returns n cryptographically random bytes encoded as hex.
func GenerateRandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// GenerateRecoveryCodes generates count one-time human-readable recovery codes (XXXX-XXXX-XXXX).
func GenerateRecoveryCodes(count int) ([]string, error) {
	if count <= 0 {
		count = 8
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]string, 0, count)
	buf := make([]byte, 12)
	for i := 0; i < count; i++ {
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		var sb strings.Builder
		for j, v := range buf {
			if j == 4 || j == 8 {
				sb.WriteByte('-')
			}
			sb.WriteByte(alphabet[int(v)%len(alphabet)])
		}
		out = append(out, sb.String())
	}
	clear(buf)
	return out, nil
}

// GenerateTOTPSecret creates a 20-byte (160-bit) RFC 6238 base32 secret without padding.
func GenerateTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	defer clear(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

// BuildOTPAuthURI builds an otpauth://totp/... URI compatible with authenticator apps.
func BuildOTPAuthURI(issuer, account, base32Secret string) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{}
	q.Set("secret", base32Secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// VerifyTOTP validates a 6-digit RFC 6238 TOTP code with +-1 step skew and replay protection (step > lastStep).
func VerifyTOTP(base32Secret, code string, now time.Time, lastStep int64) (int64, bool) {
	b := []byte(base32Secret)
	defer clear(b)
	return VerifyTOTPBytes(b, code, now, lastStep)
}

// VerifyTOTPBytes validates a 6-digit RFC 6238 TOTP code directly from zeroable secret bytes without string heap copies.
func VerifyTOTPBytes(base32Secret []byte, code string, now time.Time, lastStep int64) (int64, bool) {
	clean := strings.TrimSpace(strings.ReplaceAll(code, " ", ""))
	if len(clean) != 6 {
		return 0, false
	}
	trimmed := bytes.ToUpper(bytes.TrimSpace(base32Secret))
	defer clear(trimmed)
	if len(trimmed) == 0 {
		return 0, false
	}
	enc := base32.StdEncoding.WithPadding(base32.NoPadding)
	sec := make([]byte, enc.DecodedLen(len(trimmed)))
	n, err := enc.Decode(sec, trimmed)
	if err != nil || n == 0 {
		clear(sec)
		return 0, false
	}
	defer clear(sec)
	sec = sec[:n]

	curStep := now.Unix() / 30
	for delta := int64(-1); delta <= 1; delta++ {
		step := curStep + delta
		if step <= lastStep {
			continue
		}
		expected := computeTOTPCode(sec, step)
		if subtle.ConstantTimeCompare([]byte(clean), []byte(expected)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func computeTOTPCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binCode := (int(sum[offset]&0x7f) << 24) |
		(int(sum[offset+1]&0xff) << 16) |
		(int(sum[offset+2]&0xff) << 8) |
		int(sum[offset+3]&0xff)
	return fmt.Sprintf("%06d", binCode%1_000_000)
}

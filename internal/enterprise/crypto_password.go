package enterprise

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// HashRecoveryCode hashes a high-entropy random recovery code with domain-separated HMAC-SHA256.
func (k *KeyRing) HashRecoveryCode(code string) (string, error) {
	sub, err := k.cachedSubkey(1, DomainRecoveryHMAC)
	if err != nil {
		return "", err
	}
	norm := strings.ToUpper(strings.TrimSpace(code))
	mac := hmac.New(sha256.New, sub)
	mac.Write([]byte(norm))
	return "hmac:" + hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyRecoveryCode verifies a recovery code against either a fast HMAC hash or a legacy Argon2id hash.
func (k *KeyRing) VerifyRecoveryCode(code, storedHash string) bool {
	if strings.HasPrefix(storedHash, "hmac:") {
		got, err := k.HashRecoveryCode(code)
		if err != nil || len(got) != len(storedHash) {
			return false
		}
		return subtle.ConstantTimeCompare([]byte(got), []byte(storedHash)) == 1
	}
	return k.VerifyPassword(strings.ToUpper(strings.TrimSpace(code)), storedHash)
}

func (k *KeyRing) acquireArgon(ctx context.Context) error {
	select {
	case k.argonWaitSem <- struct{}{}:
	default:
		return ErrTooManyStreams
	}
	select {
	case k.argonSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		<-k.argonWaitSem
		return ctx.Err()
	}
}

func (k *KeyRing) releaseArgon() {
	<-k.argonSem
	<-k.argonWaitSem
}

// HashPassword computes a PHC-encoded Argon2id password hash bounded by the concurrency semaphore.
func (k *KeyRing) HashPassword(password string) (string, error) {
	if err := k.acquireArgon(context.Background()); err != nil {
		return "", err
	}
	defer k.releaseArgon()
	return hashArgon2idRaw(password)
}

func hashArgon2idRaw(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	pwBytes := []byte(password)
	defer clear(pwBytes)
	mem := activeArgonMemory()
	hash := argon2.IDKey(pwBytes, salt, argonTime, mem, argonThreads, argonKeyLen)
	defer clear(hash)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, mem, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// VerifyPasswordCtx checks password against a PHC Argon2id hash respecting ctx cancellation and queue saturation.
func (k *KeyRing) VerifyPasswordCtx(ctx context.Context, password, encoded string) (bool, error) {
	if err := k.acquireArgon(ctx); err != nil {
		return false, err
	}
	defer k.releaseArgon()
	return verifyArgon2idHash(password, encoded), nil
}

// VerifyPassword checks password against a PHC Argon2id hash in constant time (semaphore-bounded).
func (k *KeyRing) VerifyPassword(password, encoded string) bool {
	ok, err := k.VerifyPasswordCtx(context.Background(), password, encoded)
	return err == nil && ok
}

// DummyVerifyPassword performs a constant-work Argon2id check for non-existent usernames to prevent timing enumeration.
func (k *KeyRing) DummyVerifyPassword(password string) {
	_, _ = k.VerifyPasswordCtx(context.Background(), password, k.dummyHashStr)
}

func verifyArgon2idHash(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var mem uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &p); err != nil || mem == 0 || t == 0 || p == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	pwBytes := []byte(password)
	defer clear(pwBytes)
	got := argon2.IDKey(pwBytes, salt, t, mem, p, uint32(len(want)))
	defer clear(got)
	return subtle.ConstantTimeCompare(got, want) == 1
}

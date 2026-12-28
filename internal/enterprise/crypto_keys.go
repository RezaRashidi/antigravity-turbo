package enterprise

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
	"golang.org/x/crypto/hkdf"
)

const (
	argonTime       = 3
	argonMemoryProd = 64 * 1024 // 64 MiB
	argonMemoryTest = 8 * 1024  // 8 MiB under ANTIGRAVITY_TEST=1 for fast -race suites
	argonThreads    = 4
	argonKeyLen     = 32
	argonSaltLen    = 16

	// HKDF domain separation labels.
	DomainTOTPEnc       = "totp-enc-v1"
	DomainUpstreamEnc   = "upstream-enc-v1"
	DomainTokenHMAC     = "token-hmac-v1"
	DomainCacheAffinity = "cache-affinity-v1"
	DomainRecoveryHMAC  = "recovery-hmac-v1"
)

var (
	dummyHashOnce sync.Once
	dummyHashVal  string
)

type subkeyCacheKey struct {
	ver    int
	domain string
}

// KeyRing manages versioned Master Keys, cached HKDF domain subkeys/AEADs, bounded Argon2id password
// hashing, AES-256-GCM encryption, and domain-separated HMAC derivation.
type KeyRing struct {
	mu           sync.RWMutex
	activeVer    int
	masterKeys   map[int][]byte
	subkeys      map[subkeyCacheKey][]byte
	aeads        map[subkeyCacheKey]cipher.AEAD
	argonSem     chan struct{}
	argonWaitSem chan struct{}
	dummyHashStr string
	keyFilePath  string
}

func activeArgonMemory() uint32 {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return argonMemoryTest
	}
	return argonMemoryProd
}

func processDummyArgonHash() string {
	dummyHashOnce.Do(func() {
		h, err := hashArgon2idRaw("dummy-constant-work-sentinel-password")
		if err == nil {
			dummyHashVal = h
		}
	})
	return dummyHashVal
}

// NewKeyRing loads or creates a versioned Master Key from env, systemd LoadCredential, or keyFilePath.
// Never overwrites an existing keyFilePath on non-ErrNotExist read or decode errors.
func NewKeyRing(keyFilePath string) (*KeyRing, error) {
	keys, maxVer, err := loadOrCreateMasterKeys(keyFilePath)
	if err != nil {
		return nil, err
	}
	return newKeyRingWithMap(keys, maxVer, keyFilePath), nil
}

// NewKeyRingFromBytes constructs a KeyRing directly from a 32-byte key (tests / offline rotation).
func NewKeyRingFromBytes(masterKey []byte) (*KeyRing, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("%w: master key must be 32 bytes", ErrInvalidInput)
	}
	cp := make([]byte, 32)
	copy(cp, masterKey)
	return newKeyRingWithMap(map[int][]byte{1: cp}, 1, ""), nil
}

func newKeyRingWithMap(keys map[int][]byte, activeVer int, keyFilePath string) *KeyRing {
	return &KeyRing{
		activeVer:    activeVer,
		masterKeys:   keys,
		subkeys:      make(map[subkeyCacheKey][]byte, 8),
		aeads:        make(map[subkeyCacheKey]cipher.AEAD, 4),
		argonSem:     make(chan struct{}, 2),
		argonWaitSem: make(chan struct{}, 16),
		dummyHashStr: processDummyArgonHash(),
		keyFilePath:  keyFilePath,
	}
}

func loadOrCreateMasterKeys(keyFilePath string) (map[int][]byte, int, error) {
	if envVal := strings.TrimSpace(os.Getenv("ANTIGRAVITY_ENTERPRISE_MASTER_KEY")); envVal != "" {
		return parseMasterKeyMaterial(envVal)
	}
	if credDir := strings.TrimSpace(os.Getenv("CREDENTIALS_DIRECTORY")); credDir != "" {
		credPath := filepath.Join(credDir, "master_key")
		b, err := os.ReadFile(credPath)
		if err == nil && len(strings.TrimSpace(string(b))) > 0 {
			defer clear(b)
			return parseMasterKeyMaterial(strings.TrimSpace(string(b)))
		}
	}
	if strings.TrimSpace(keyFilePath) == "" {
		return nil, 0, fmt.Errorf("%w: master key path required", ErrInvalidInput)
	}
	b, err := os.ReadFile(keyFilePath)
	if err == nil {
		defer clear(b)
		_ = os.Chmod(keyFilePath, 0o600)
		return parseMasterKeyMaterial(strings.TrimSpace(string(b)))
	}
	if !errors.Is(err, os.ErrNotExist) {
		// Fail closed: NEVER overwrite an existing key file on EACCES/EMFILE/IO errors.
		return nil, 0, fmt.Errorf("enterprise.keyring read %s: %w", keyFilePath, err)
	}
	if err := os.MkdirAll(filepath.Dir(keyFilePath), 0o700); err != nil {
		return nil, 0, fmt.Errorf("enterprise.keyring mkdir: %w", err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, 0, fmt.Errorf("enterprise.keyring rand: %w", err)
	}
	payload := []byte("v1:" + hex.EncodeToString(buf) + "\n")
	defer clear(payload)
	if err := safefs.WriteFileAtomic(keyFilePath, payload, 0o600); err != nil {
		clear(buf)
		return nil, 0, fmt.Errorf("enterprise.keyring write: %w", err)
	}
	return map[int][]byte{1: buf}, 1, nil
}

// parseMasterKeyMaterial parses either a legacy single-line key or versioned "v1:<hex>\nv2:<hex>" lines.
func parseMasterKeyMaterial(raw string) (map[int][]byte, int, error) {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	keys := make(map[int][]byte, len(lines))
	maxVer := 0
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if strings.HasPrefix(s, "v") && strings.Contains(s, ":") {
			parts := strings.SplitN(s, ":", 2)
			ver, err := strconv.Atoi(strings.TrimPrefix(parts[0], "v"))
			if err != nil || ver <= 0 {
				return nil, 0, fmt.Errorf("%w: invalid key version line", ErrInvalidInput)
			}
			k, err := decodeKeyMaterial(strings.TrimSpace(parts[1]))
			if err != nil {
				return nil, 0, err
			}
			keys[ver] = k
			if ver > maxVer {
				maxVer = ver
			}
			continue
		}
		k, err := decodeKeyMaterial(s)
		if err != nil {
			return nil, 0, err
		}
		keys[1] = k
		if maxVer < 1 {
			maxVer = 1
		}
	}
	if len(keys) == 0 {
		return nil, 0, fmt.Errorf("%w: empty master key file", ErrInvalidInput)
	}
	return keys, maxVer, nil
}

func decodeKeyMaterial(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, fmt.Errorf("%w: master key must be 32-byte hex or base64", ErrInvalidInput)
}

// ActiveVersion returns the currently active master key version.
func (k *KeyRing) ActiveVersion() int {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.activeVer
}

// RotateKey installs a new 32-byte master key as the next active version and persists versioned keys if backed by a file.
func (k *KeyRing) RotateKey(newKey []byte) (int, error) {
	if len(newKey) != 32 {
		return 0, fmt.Errorf("%w: rotated key must be 32 bytes", ErrInvalidInput)
	}
	cp := make([]byte, 32)
	copy(cp, newKey)
	k.mu.Lock()
	defer k.mu.Unlock()
	nextVer := k.activeVer + 1
	k.masterKeys[nextVer] = cp
	k.activeVer = nextVer
	if k.keyFilePath != "" {
		if err := k.persistKeyFileLocked(); err != nil {
			delete(k.masterKeys, nextVer)
			clear(cp)
			k.activeVer = nextVer - 1
			return 0, err
		}
	}
	return k.activeVer, nil
}

func (k *KeyRing) persistKeyFileLocked() error {
	vers := make([]int, 0, len(k.masterKeys))
	for v := range k.masterKeys {
		vers = append(vers, v)
	}
	sort.Ints(vers)
	var sb strings.Builder
	for _, v := range vers {
		sb.WriteString("v")
		sb.WriteString(strconv.Itoa(v))
		sb.WriteByte(':')
		sb.WriteString(hex.EncodeToString(k.masterKeys[v]))
		sb.WriteByte('\n')
	}
	payload := []byte(sb.String())
	defer clear(payload)
	return safefs.WriteFileAtomic(k.keyFilePath, payload, 0o600)
}

// Close zeroes all master keys and cached HKDF subkeys in memory.
func (k *KeyRing) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, buf := range k.masterKeys {
		clear(buf)
	}
	for _, buf := range k.subkeys {
		clear(buf)
	}
	k.masterKeys = nil
	k.subkeys = nil
	k.aeads = nil
}

func (k *KeyRing) cachedSubkey(ver int, domain string) ([]byte, error) {
	ck := subkeyCacheKey{ver: ver, domain: domain}
	k.mu.RLock()
	if sub, ok := k.subkeys[ck]; ok {
		k.mu.RUnlock()
		return sub, nil
	}
	k.mu.RUnlock()

	k.mu.Lock()
	defer k.mu.Unlock()
	if sub, ok := k.subkeys[ck]; ok {
		return sub, nil
	}
	mk, ok := k.masterKeys[ver]
	if !ok {
		return nil, fmt.Errorf("enterprise.keyring: unknown key version %d", ver)
	}
	r := hkdf.New(sha256.New, mk, []byte("antigravity-enterprise-hkdf-salt-v1"), []byte(domain))
	sub := make([]byte, 32)
	if _, err := io.ReadFull(r, sub); err != nil {
		clear(sub)
		return nil, fmt.Errorf("enterprise.keyring hkdf: %w", err)
	}
	if k.subkeys == nil {
		k.subkeys = make(map[subkeyCacheKey][]byte, 8)
	}
	k.subkeys[ck] = sub
	return sub, nil
}

func (k *KeyRing) cachedAEAD(ver int, domain string) (cipher.AEAD, error) {
	ck := subkeyCacheKey{ver: ver, domain: domain}
	k.mu.RLock()
	if a, ok := k.aeads[ck]; ok {
		k.mu.RUnlock()
		return a, nil
	}
	k.mu.RUnlock()

	sub, err := k.cachedSubkey(ver, domain)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(sub)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	k.mu.Lock()
	if k.aeads == nil {
		k.aeads = make(map[subkeyCacheKey]cipher.AEAD, 4)
	}
	k.aeads[ck] = gcm
	k.mu.Unlock()
	return gcm, nil
}

// Encrypt seals plaintext under a cached domain-separated HKDF subkey using AES-256-GCM.
// Wire format: v<ver>:<nonce_b64>:<ciphertext_b64>
func (k *KeyRing) Encrypt(domain string, plaintext []byte) (string, error) {
	k.mu.RLock()
	ver := k.activeVer
	k.mu.RUnlock()

	gcm, err := k.cachedAEAD(ver, domain)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, plaintext, []byte(domain))
	return fmt.Sprintf("v%d:%s:%s", ver, base64.RawURLEncoding.EncodeToString(nonce), base64.RawURLEncoding.EncodeToString(ct)), nil
}

// Decrypt opens a versioned AES-256-GCM ciphertext produced by Encrypt.
func (k *KeyRing) Decrypt(domain, encoded string) (SecretBytes, error) {
	parts := strings.Split(encoded, ":")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "v") {
		return nil, fmt.Errorf("%w: malformed ciphertext", ErrInvalidInput)
	}
	ver, err := strconv.Atoi(strings.TrimPrefix(parts[0], "v"))
	if err != nil || ver <= 0 {
		return nil, fmt.Errorf("%w: invalid key version", ErrInvalidInput)
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid nonce", ErrInvalidInput)
	}
	ct, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ciphertext", ErrInvalidInput)
	}
	gcm, err := k.cachedAEAD(ver, domain)
	if err != nil {
		return nil, err
	}
	pt, err := gcm.Open(nil, nonce, ct, []byte(domain))
	if err != nil {
		return nil, fmt.Errorf("enterprise.keyring decrypt failed: %w", ErrUnauthorized)
	}
	return SecretBytes(pt), nil
}

// HMACToken hashes a bearer token using the cached version-1 HKDF token pepper (zero HKDF allocations on hot path).
func (k *KeyRing) HMACToken(rawToken string) (string, error) {
	sub, err := k.cachedSubkey(1, DomainTokenHMAC)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, sub)
	mac.Write([]byte(rawToken))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// HMACCacheAffinity derives an unforgeable per-user prompt cache affinity key isolating users from each other.
func (k *KeyRing) HMACCacheAffinity(userID, cascadeID string) string {
	sub, err := k.cachedSubkey(1, DomainCacheAffinity)
	if err != nil {
		sum := sha256.Sum256([]byte(userID + ":" + cascadeID))
		return hex.EncodeToString(sum[:16])
	}
	mac := hmac.New(sha256.New, sub)
	mac.Write([]byte(userID))
	mac.Write([]byte{0})
	mac.Write([]byte(cascadeID))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// HMACSessionUUID derives a deterministic RFC 4122 UUIDv4 string for namespacing upstream session/trajectory IDs.
func (k *KeyRing) HMACSessionUUID(accountID, userID, rawID string) string {
	sub, err := k.cachedSubkey(1, DomainCacheAffinity)
	var b [16]byte
	if err == nil {
		mac := hmac.New(sha256.New, sub)
		mac.Write([]byte(accountID))
		mac.Write([]byte{0})
		mac.Write([]byte(userID))
		mac.Write([]byte{0})
		mac.Write([]byte(rawID))
		copy(b[:], mac.Sum(nil)[:16])
	} else {
		sum := sha256.Sum256([]byte(accountID + ":" + userID + ":" + rawID))
		copy(b[:], sum[:16])
	}
	b[6] = (b[6] & 0x0f) | 0x40 // UUID version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

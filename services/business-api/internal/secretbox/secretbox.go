package secretbox

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
)

const (
	keySize            = 32
	maxKeyVersions     = 8
	maxKeyringFileSize = 16 * 1024
)

var (
	ErrInvalidKeyring      = errors.New("invalid secret keyring")
	ErrInsecureKeyringFile = errors.New("insecure secret keyring file")
	ErrUnknownKEK          = errors.New("secret KEK unavailable")
	ErrCorruptEnvelope     = errors.New("corrupt secret envelope")
)

// Keyring 保存当前写入版本和有限数量的可读历史 KEK。
type Keyring struct {
	currentVersion string
	keys           map[string][keySize]byte
}

// Sealed 是不包含领域明文的最小 AES-GCM 密文载体。
type Sealed struct {
	KEKVersion string
	Nonce      []byte
	Ciphertext []byte
}

type keyringFile struct {
	CurrentVersion string            `json:"current_version"`
	Keys           map[string]string `json:"keys"`
}

// NewKeyring 校验所有 KEK 均为 256 位，并确保当前版本可用。
func NewKeyring(currentVersion string, keys map[string][]byte) (Keyring, error) {
	if !validIdentifier(currentVersion) || len(keys) == 0 || len(keys) > maxKeyVersions {
		return Keyring{}, ErrInvalidKeyring
	}
	result := Keyring{currentVersion: currentVersion, keys: make(map[string][keySize]byte, len(keys))}
	for version, value := range keys {
		if !validIdentifier(version) || len(value) != keySize {
			return Keyring{}, ErrInvalidKeyring
		}
		var key [keySize]byte
		copy(key[:], value)
		result.keys[version] = key
	}
	if _, ok := result.keys[currentVersion]; !ok {
		return Keyring{}, ErrInvalidKeyring
	}
	return result, nil
}

// LoadKeyringFile 从受限 JSON 文件加载版本化 KEK，生产环境可强制私有权限。
func LoadKeyringFile(path string, requirePrivatePermissions bool) (Keyring, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return Keyring{}, ErrInvalidKeyring
	}
	if requirePrivatePermissions && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return Keyring{}, ErrInsecureKeyringFile
	}
	file, err := os.Open(path)
	if err != nil {
		return Keyring{}, ErrInvalidKeyring
	}
	defer file.Close()
	payload, err := io.ReadAll(io.LimitReader(file, maxKeyringFileSize+1))
	if err != nil || len(payload) == 0 || len(payload) > maxKeyringFileSize {
		return Keyring{}, ErrInvalidKeyring
	}
	var config keyringFile
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Keyring{}, ErrInvalidKeyring
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Keyring{}, ErrInvalidKeyring
	}
	decoded := make(map[string][]byte, len(config.Keys))
	for version, encoded := range config.Keys {
		value, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || len(value) != keySize {
			clear(value)
			return Keyring{}, ErrInvalidKeyring
		}
		decoded[version] = value
	}
	keyring, err := NewKeyring(config.CurrentVersion, decoded)
	for _, value := range decoded {
		clear(value)
	}
	return keyring, err
}

func (k Keyring) CurrentVersion() string { return k.currentVersion }

// Seal 使用随机 nonce 和调用方提供的领域 AAD 加密明文。
func (k Keyring) Seal(plaintext, aad []byte) (Sealed, error) {
	key, ok := k.keys[k.currentVersion]
	if !ok {
		return Sealed{}, ErrUnknownKEK
	}
	block, err := aes.NewCipher(key[:])
	clear(key[:])
	if err != nil {
		return Sealed{}, ErrInvalidKeyring
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return Sealed{}, ErrInvalidKeyring
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return Sealed{}, ErrCorruptEnvelope
	}
	return Sealed{KEKVersion: k.currentVersion, Nonce: nonce, Ciphertext: gcm.Seal(nil, nonce, plaintext, aad)}, nil
}

// Open 只接受匹配 KEK 版本与领域 AAD 的密文。
func (k Keyring) Open(value Sealed, aad []byte) ([]byte, error) {
	key, ok := k.keys[value.KEKVersion]
	if !ok {
		return nil, ErrUnknownKEK
	}
	block, err := aes.NewCipher(key[:])
	clear(key[:])
	if err != nil {
		return nil, ErrUnknownKEK
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(value.Nonce) != gcm.NonceSize() || len(value.Ciphertext) < gcm.Overhead() {
		return nil, ErrCorruptEnvelope
	}
	plaintext, err := gcm.Open(nil, value.Nonce, value.Ciphertext, aad)
	if err != nil {
		return nil, ErrCorruptEnvelope
	}
	return plaintext, nil
}

func validIdentifier(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

package referral

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"strings"
)

var ErrPayeeProtectionUnavailable = errors.New("withdrawal payee protection is unavailable")

// protectPayeeAccount 将原始收款账号转换为仅服务端可解密的密文引用，避免明文进入账本。
func protectPayeeAccount(account string) (masked, encryptedRef string, err error) {
	account = strings.TrimSpace(account)
	if account == "" {
		return "", "", ErrInvalidArgument
	}
	keyText := strings.TrimSpace(os.Getenv("WITHDRAWAL_ACCOUNT_ENCRYPTION_KEY"))
	if keyText == "" {
		if file := strings.TrimSpace(os.Getenv("WITHDRAWAL_ACCOUNT_ENCRYPTION_KEY_FILE")); file != "" {
			if value, readErr := os.ReadFile(file); readErr == nil {
				keyText = strings.TrimSpace(string(value))
			}
		}
	}
	key, err := base64.StdEncoding.DecodeString(keyText)
	if err != nil || len(key) != 32 {
		return "", "", ErrPayeeProtectionUnavailable
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", ErrPayeeProtectionUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", ErrPayeeProtectionUnavailable
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", "", ErrPayeeProtectionUnavailable
	}
	ciphertext := gcm.Seal(nil, nonce, []byte(account), nil)
	encoded := base64.RawURLEncoding.EncodeToString(append(nonce, ciphertext...))
	return maskPayeeAccount(account), "v1:" + encoded, nil
}

func maskPayeeAccount(account string) string {
	runes := []rune(strings.TrimSpace(account))
	if len(runes) <= 4 {
		return "****"
	}
	return strings.Repeat("*", len(runes)-4) + string(runes[len(runes)-4:])
}

// Package crypto 负责凭据保护（宪章原则 I）：主密钥、上游凭据的加密封装、
// 对外 Key 的指纹与掩码，以及日志脱敏。全部使用标准库原语。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tgw/internal/model"
)

// MasterKeyFile 是主密钥在数据目录里的文件名。
const MasterKeyFile = "master.key"

// LoadOrCreateMasterKey 加载数据目录里的主密钥；不存在时生成一个 32 字节的随机密钥。
func LoadOrCreateMasterKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, MasterKeyFile)
	if raw, err := os.ReadFile(path); err == nil {
		if len(raw) != 32 {
			return nil, fmt.Errorf("主密钥文件 %s 的长度是 %d 字节，应为 32 字节；请移走该文件后重启以生成新密钥（已加密的凭据需要重新录入）", path, len(raw))
		}
		return raw, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取主密钥失败：%w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("生成主密钥失败：%w", err)
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, fmt.Errorf("写入主密钥失败：%w", err)
	}
	return key, nil
}

// UpstreamAAD 返回加密上游凭据时使用的附加认证数据，把密文绑定到具体的记录。
func UpstreamAAD(id int64) []byte {
	return []byte(fmt.Sprintf("upstream:%d", id))
}

// Seal 用 AES-256-GCM 加密，返回密文与随机数。
func Seal(key, aad, plaintext []byte) (ct, nonce []byte, err error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return gcm.Seal(nil, nonce, plaintext, aad), nonce, nil
}

// Open 解密 Seal 的输出。密文被篡改或绑定到别的记录时返回错误。
func Open(key, aad, ct, nonce []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ct, aad)
}

// HashKey 返回对外 Key 的 SHA-256 指纹，数据库只保存它。
func HashKey(plaintext string) []byte {
	sum := sha256.Sum256([]byte(plaintext))
	return sum[:]
}

// KeyHashHex 返回指纹的十六进制表示，用作内存索引的键。
func KeyHashHex(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// NewPlaintext 生成一个新的对外 Key 明文。
func NewPlaintext() string { return model.NewKeyPlaintext() }

// Hint 返回对外 Key 的掩码，例如 sk-tgw-…7f3a。
func Hint(plaintext string) string {
	if len(plaintext) < 12 {
		return "…"
	}
	return plaintext[:7] + "…" + plaintext[len(plaintext)-4:]
}

// MaskCredential 返回上游凭据的掩码片段，只保留末 4 位；短凭据只返回星号。
func MaskCredential(secret string) string {
	if secret == "" {
		return ""
	}
	if len(secret) <= 4 {
		return strings.Repeat("*", len(secret))
	}
	return "…" + secret[len(secret)-4:]
}

// safeHeaders 是可以写进日志的请求头；其余请求头一律不记录。
var safeHeaders = map[string]bool{
	"content-type": true, "accept": true, "user-agent": true,
	"anthropic-version": true, "anthropic-beta": true,
}

// SafeHeader 报告某个请求头是否可以安全地写进日志。
func SafeHeader(name string) bool { return safeHeaders[strings.ToLower(name)] }

// RedactHint 把上游错误里的一句话摘要裁短，去掉换行，避免日志里出现大段内容。
func RedactHint(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	r := []rune(s)
	if len(r) > 200 {
		r = r[:200]
	}
	return strings.TrimSpace(string(r))
}

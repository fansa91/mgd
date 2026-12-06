package client

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"
)

func TestMD5Hash(t *testing.T) {
	got := md5Hash("hello")
	want := md5.Sum([]byte("hello"))
	wantHex := hex.EncodeToString(want[:])
	if got != wantHex {
		t.Fatalf("md5Hash(\"hello\") = %q, want %q", got, wantHex)
	}
	// 长度应为 32 位小写 hex
	if len(got) != 32 {
		t.Fatalf("md5Hash length = %d, want 32", len(got))
	}
	if strings.ToLower(got) != got {
		t.Fatalf("md5Hash returned uppercase: %q", got)
	}
}

func TestCalculateMid(t *testing.T) {
	guid := "aabbccdd11223344aabbccdd11223344"
	got := calculateMid(guid)
	// mid 应是纯数字字符串
	if got == "" {
		t.Fatal("calculateMid returned empty string")
	}
	for _, c := range got {
		if c < '0' || c > '9' {
			t.Fatalf("calculateMid returned non-digit char %q in %q", c, got)
		}
	}
}

func TestGenerateGUID(t *testing.T) {
	got := generateGUID()
	// UUID v4 格式：8-4-4-4-12
	parts := strings.Split(got, "-")
	if len(parts) != 5 {
		t.Fatalf("generateGUID returned %d parts, want 5: %q", len(parts), got)
	}
	wantLens := []int{8, 4, 4, 4, 12}
	for i, p := range parts {
		if len(p) != wantLens[i] {
			t.Fatalf("generateGUID part %d length = %d, want %d: %q", i, len(p), wantLens[i], got)
		}
	}
	// 两次调用应不同（随机）
	if got == generateGUID() {
		t.Fatal("generateGUID produced identical results twice")
	}
}

func TestRandomString(t *testing.T) {
	got := randomString(10)
	if len(got) != 10 {
		t.Fatalf("randomString(10) length = %d, want 10", len(got))
	}
	for _, c := range got {
		if !(c >= '0' && c <= '9') && !(c >= 'A' && c <= 'Z') {
			t.Fatalf("randomString returned unexpected char %q in %q", c, got)
		}
	}
}

func TestFakeMAC(t *testing.T) {
	got := fakeMAC()
	parts := strings.Split(got, ":")
	if len(parts) != 6 {
		t.Fatalf("fakeMAC returned %d parts, want 6: %q", len(parts), got)
	}
	for _, p := range parts {
		if len(p) != 2 {
			t.Fatalf("fakeMAC part %q not 2 hex digits", p)
		}
	}
}

func TestPckc7PadUnpad(t *testing.T) {
	plain := []byte("hello world")
	padded := pkcs7Pad(plain, 16)
	if len(padded)%16 != 0 {
		t.Fatalf("pkcs7Pad length %d not multiple of 16", len(padded))
	}
	if len(padded) != 16 {
		t.Fatalf("pkcs7Pad(11 bytes, 16) = %d bytes, want 16", len(padded))
	}
	unpadded, err := pkcs7Unpad(padded, 16)
	if err != nil {
		t.Fatalf("pkcs7Unpad error: %v", err)
	}
	if string(unpadded) != "hello world" {
		t.Fatalf("round-trip mismatch: %q", unpadded)
	}
}

func TestPckc7UnpadInvalid(t *testing.T) {
	// 长度不是块大小的整数倍
	_, err := pkcs7Unpad(make([]byte, 5), 16)
	if err == nil {
		t.Fatal("expected error for non-block-multiple length")
	}
	// 空输入
	_, err = pkcs7Unpad([]byte{}, 16)
	if err == nil {
		t.Fatal("expected error for empty input")
	}
}

func TestAESCBCEncryptDecrypt(t *testing.T) {
	// 使用 seal 的 key 派生方式：MD5(6字符key) 的 hex 是 32 位，取前 16 字符做 key，后 16 字符做 IV
	keyStr := "abcdef"
	sumHex := md5Hash(keyStr) // 32 位 hex
	key := []byte(sumHex[:16])
	iv := []byte(sumHex[16:32])

	plain := []byte("test plaintext data for AES-CBC")
	encrypted, err := aesCBCEncrypt(plain, key, iv)
	if err != nil {
		t.Fatalf("aesCBCEncrypt error: %v", err)
	}
	decrypted, err := aesCBCDecrypt(encrypted, key, iv)
	if err != nil {
		t.Fatalf("aesCBCDecrypt error: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Fatalf("AES round-trip mismatch: got %q, want %q", decrypted, plain)
	}
}

func TestSealOpen(t *testing.T) {
	plain := []byte(`{"aes":"test","uid":1}`)
	s, err := seal(plain)
	if err != nil {
		t.Fatalf("seal error: %v", err)
	}
	if s.Key == "" {
		t.Fatal("seal returned empty key")
	}
	if s.Body == "" {
		t.Fatal("seal returned empty body")
	}
	// 用 open 解密
	decrypted, err := open(s.Body, s.Key)
	if err != nil {
		t.Fatalf("open error: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Fatalf("seal/open round-trip mismatch: got %q, want %q", decrypted, plain)
	}
}

func TestOpenRaw(t *testing.T) {
	// openRaw 直接解密原始字节（非 base64）
	// 使用与 seal 相同的 key 派生：MD5(keyStr) hex 前 16 字符做 key，后 16 字符做 IV
	keyStr := "123456"
	sumHex := md5Hash(keyStr)
	key := []byte(sumHex[:16])
	iv := []byte(sumHex[16:32])

	plain := []byte("raw bytes test")
	encrypted, err := aesCBCEncrypt(plain, key, iv)
	if err != nil {
		t.Fatalf("encrypt error: %v", err)
	}
	decrypted, err := openRaw(encrypted, keyStr)
	if err != nil {
		t.Fatalf("openRaw error: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Fatalf("openRaw round-trip mismatch: got %q, want %q", decrypted, plain)
	}
}

func TestSignatureAndroidParams(t *testing.T) {
	// 签名应是 32 位 hex
	params := map[string]string{
		"keyword": "test",
		"page":    "1",
	}
	sig := signatureAndroidParams(params, "", kugouSaltStandard)
	if len(sig) != 32 {
		t.Fatalf("signature length = %d, want 32", len(sig))
	}
	if strings.ToLower(sig) != sig {
		t.Fatalf("signature not lowercase: %q", sig)
	}
}

func TestSignKey(t *testing.T) {
	sig := signKey("abc123", "mid000", "0", "1005", kugouSignKeySaltStandard)
	if len(sig) != 32 {
		t.Fatalf("signKey length = %d, want 32", len(sig))
	}
}

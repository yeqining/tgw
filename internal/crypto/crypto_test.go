package crypto

import (
	"bytes"
	"testing"
)

func TestMasterKeyRoundTrip(t *testing.T) {
	dir := t.TempDir()
	key, err := LoadOrCreateMasterKey(dir)
	if err != nil || len(key) != 32 {
		t.Fatalf("首次生成失败：len=%d err=%v", len(key), err)
	}
	again, err := LoadOrCreateMasterKey(dir)
	if err != nil || !bytes.Equal(key, again) {
		t.Fatalf("二次加载应当得到同一个密钥：err=%v", err)
	}
}

func TestSealOpenBindsAAD(t *testing.T) {
	key, _ := LoadOrCreateMasterKey(t.TempDir())
	ct, nonce, err := Seal(key, []byte("upstream:1"), []byte("sk-secret"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Open(key, []byte("upstream:1"), ct, nonce)
	if err != nil || string(got) != "sk-secret" {
		t.Fatalf("解密结果不对：got=%q err=%v", got, err)
	}
	if _, err := Open(key, []byte("upstream:2"), ct, nonce); err == nil {
		t.Fatal("换了绑定记录的 id 仍然解密成功")
	}
}

func TestKeyMaterial(t *testing.T) {
	k := NewPlaintext()
	if len(k) != len("sk-tgw-")+40 {
		t.Errorf("Key 明文长度不对：%q", k)
	}
	if h := Hint(k); h != "sk-tgw-…"+k[len(k)-4:] {
		t.Errorf("掩码不对：%q", h)
	}
	if len(HashKey(k)) != 32 || KeyHashHex(k) != KeyHashHex(k) {
		t.Error("指纹不稳定")
	}
	if MaskCredential("abcd1234") != "…1234" || MaskCredential("ab") != "**" {
		t.Error("凭据掩码不对")
	}
	if SafeHeader("Authorization") || SafeHeader("x-api-key") || !SafeHeader("anthropic-beta") {
		t.Error("请求头白名单不对")
	}
}

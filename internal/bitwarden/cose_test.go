package bitwarden

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func count(from, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(from + i)
	}
	return b
}

// Messages written by Bitwarden's own SDK (its published test vectors).
const (
	sdkXChaCha = "83581ca3013a0001116f03182a0450000102030405060708090a0b0c0d0e0fa10558184e141c9db4f683dc526848494b2b458bd8a791dc43a890ad58237feac253bdac411d9c496257e757810feb7f7d61d333d4d3020d247b350c1fbf280daf"
	sdkCBCHMAC = "83581ca3013a0001117a03182a0450ac4ecffb2e087a59180d1dd19950b8e9a10550374b73bdac31c5ad56c2d00725dc1a8d58407e8baa0b2d479d330b588fd13714e965123b06da43fd7d543e79b9fada21a2804db49d320d11096ad6dcf1a5791acad3b90211b485e526b4f90d717c432470fe"
	sdkCBCText = "7.g1g/owE6AAERegN4I2FwcGxpY2F0aW9uL3guYml0d2FyZGVuLnV0ZjgtcGFkZGVkBFCsTs/7Lgh6WRgNHdGZULjpoQVQXYJbsJat2eG+9CcclU7mqVhwKiZITE/+y7LqmpX+A+QS7iZ3Ng/0/+zZnW/TFQ//5t5qnJl6p0GV3t804h4rSfwEGtXvI27//Uaup0KEq+XU8kwx5m4VSq8JarD48spPgxlrmpLncTpFgIh+Z6YDPc300PsAbOj+bHT+dSLFH7cRHA=="
	sdkXAESKey = "pQEEAlAAAQIDBAUGBwgJCgsMDQ4PAzoAARF5BIIDBCBYIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fAQ=="
	sdkXChaKey = "pQEEAlDib+JxbqMBlcd3KTUesbufAzoAARFvBIQDBAUGIFggt79surJXmqhPhYuuqi9ZyPfieebmtw2OsmN5SDrb4yUB"
)

func TestCoseSDKVectors(t *testing.T) {
	xkey := symKey{enc: count(0, 32), alg: coseXChaCha20Poly1305, kid: count(0, 16)}
	got, _, err := decryptCose(unhex(t, sdkXChaCha), xkey)
	if err != nil || string(got) != "Message test vector" {
		t.Fatalf("xchacha: %q, %v", got, err)
	}
	cbc := symKey{enc: count(0, 32), mac: count(32, 32)}
	got, _, err = decryptCose(unhex(t, sdkCBCHMAC), cbc)
	if err != nil || string(got) != "Message test vector" {
		t.Fatalf("cbc-hmac: %q, %v", got, err)
	}
	// Padded text, as an EncString.
	s, err := decStr(sdkCBCText, cbc)
	if err != nil || s != "Type 7 AES-256-CBC-HMAC test vector" {
		t.Fatalf("enc string: %q, %v", s, err)
	}
}

func TestCoseSDKKeys(t *testing.T) {
	for _, c := range []struct {
		name, key string
		alg       int64
	}{{"xaes", sdkXAESKey, coseXAES256GCM}, {"xchacha", sdkXChaKey, coseXChaCha20Poly1305}} {
		raw, err := base64.StdEncoding.DecodeString(c.key)
		if err != nil {
			t.Fatal(err)
		}
		k, err := bytesToSymKey(raw)
		if err != nil || k.alg != c.alg || len(k.enc) != 32 || len(k.kid) != 16 {
			t.Fatalf("%s: %+v, %v", c.name, k, err)
		}
	}
}

// The two c2sp.org/XAES-256-GCM vectors take both ways through the CMAC subkey.
func TestXAESVectors(t *testing.T) {
	for _, c := range []struct {
		key      byte
		aad, out string
	}{
		{1, "", "ce546ef63c9cc60765923609b33a9a1974e96e52daf2fcf7075e2271"},
		{3, "c2sp.org/XAES-256-GCM", "986ec1832593df5443a179437fd083bf3fdb41abd740a21f71eb769d"},
	} {
		key := symKey{enc: bytes.Repeat([]byte{c.key}, 32), alg: coseXAES256GCM}
		got, err := openAEAD(key.alg, key, []byte("ABCDEFGHIJKLMNOPQRSTUVWX"), unhex(t, c.out), []byte(c.aad))
		if err != nil || string(got) != "XAES-256-GCM" {
			t.Fatalf("key %d: %q, %v", c.key, got, err)
		}
	}
}

func TestCoseRefuses(t *testing.T) {
	msg := unhex(t, sdkXChaCha)
	key := symKey{enc: count(0, 32), alg: coseXChaCha20Poly1305, kid: count(0, 16)}
	other := key
	other.kid = count(1, 16)
	wrong := key
	wrong.enc = count(1, 32)
	xaes := key
	xaes.alg = coseXAES256GCM
	for name, k := range map[string]symKey{"another key id": other, "wrong key": wrong, "another algorithm": xaes,
		"an AES key": {enc: count(0, 32), mac: count(32, 32)}} {
		if _, _, err := decryptCose(msg, k); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	// Any changed byte and any cut must fail, and never panic.
	for i := range msg {
		bad := append([]byte{}, msg...)
		bad[i] ^= 1
		if got, _, err := decryptCose(bad, key); err == nil {
			t.Errorf("byte %d changed: opened as %q", i, got)
		}
		if _, _, err := decryptCose(msg[:i], key); err == nil {
			t.Errorf("cut at %d: opened", i)
		}
	}
	// The AES EncStrings do not go with a V2 key.
	if _, err := decryptSym(encSym(t, []byte("x"), symKey{enc: count(0, 32), mac: count(32, 32)}), key); err == nil {
		t.Error("type 2 value opened with a V2 key")
	}
}

func TestCBORLimits(t *testing.T) {
	for name, b := range map[string][]byte{
		"empty":            {},
		"length past end":  {0x5b, 0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"huge array":       {0x9a, 0xff, 0xff, 0xff, 0xff},
		"huge map":         {0xbb, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"nested":           bytes.Repeat([]byte{0x81}, 1000),
		"trailing":         {0x01, 0x01},
		"repeated map key": {0xa2, 0x01, 0x01, 0x01, 0x02},
		"list as map key":  {0xa1, 0x80, 0x01},
		"indefinite":       {0x5f, 0xff},
		"float":            {0xf9, 0x00, 0x14},
		"huge integer":     {0x3b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
	} {
		if v, err := decodeCBOR(b); err == nil {
			t.Errorf("%s: read as %v", name, v)
		}
	}
}

// The claimed length of an array is not reserved up front: nested ones would
// add up before the depth limit stops them.
func TestCBORNestedClaims(t *testing.T) {
	b := append(bytes.Repeat([]byte{0x9a, 0, 1, 0, 0}, 17), make([]byte, 65536)...)
	if _, err := decodeCBOR(b); err == nil {
		t.Fatal("read")
	}
	res := testing.Benchmark(func(tb *testing.B) {
		tb.ReportAllocs()
		for range tb.N {
			_, _ = decodeCBOR(b)
		}
	})
	if got := res.AllocedBytesPerOp(); got > 1<<20 {
		t.Errorf("%d bytes reserved for %d of input", got, len(b))
	}
}

func cborHead(major byte, n int) []byte {
	if n < 24 {
		return []byte{major<<5 | byte(n)}
	}
	if n < 256 {
		return []byte{major<<5 | 24, byte(n)}
	}
	return []byte{major<<5 | 25, byte(n >> 8), byte(n)}
}

func cborStr(major byte, b []byte) []byte { return append(cborHead(major, len(b)), b...) }

func cborInt(n int64) []byte {
	if n >= 0 {
		return cborHead(0, int(n))
	}
	m := uint32(-1 - n)
	if m < 24 {
		return []byte{1<<5 | byte(m)}
	}
	return []byte{1<<5 | 26, byte(m >> 24), byte(m >> 16), byte(m >> 8), byte(m)}
}

func coseKeyBytes(k symKey) []byte {
	return bytes.Join([][]byte{{0xa4}, cborInt(coseKeyKty), cborInt(coseKtySymmetric), cborInt(coseKeyKid), cborStr(2, k.kid),
		cborInt(coseKeyAlg), cborInt(k.alg), cborInt(coseKeyK), cborStr(2, k.enc)}, nil)
}

func padTo(b []byte, size int) []byte {
	n := max(size-len(b), 1)
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

// encCose encrypts as Bitwarden's SDK does; contentType is an int (content
// format) or the name of a type.
func encCose(t *testing.T, plain []byte, key symKey, contentType any) string {
	t.Helper()
	var ctype []byte
	switch c := contentType.(type) {
	case int:
		ctype = cborInt(int64(c))
	case string:
		ctype = cborStr(3, []byte(c))
		if c == coseContentPaddedText {
			plain = padTo(plain, 32*(1+len(plain)/32))
		}
	}
	protected := bytes.Join([][]byte{{0xa3}, cborInt(coseHdrAlg), cborInt(key.alg), cborInt(coseHdrContentType), ctype, cborInt(coseHdrKeyID), cborStr(2, key.kid)}, nil)
	var aead cipher.AEAD
	var err error
	iv := count(7, 24)
	nonce := iv
	if key.alg == coseXAES256GCM {
		sub, kerr := xaesKey(key.enc, iv[:12])
		if kerr != nil {
			t.Fatal(kerr)
		}
		block, kerr := aes.NewCipher(sub)
		if kerr != nil {
			t.Fatal(kerr)
		}
		aead, err = cipher.NewGCM(block)
		nonce = iv[12:]
	} else {
		aead, err = chacha20poly1305.NewX(key.enc)
	}
	if err != nil {
		t.Fatal(err)
	}
	ct := aead.Seal(nil, nonce, plain, encStructure(protected))
	msg := bytes.Join([][]byte{{0x83}, cborStr(2, protected), {0xa1}, cborInt(coseHdrIV), cborStr(2, iv), cborStr(2, ct)}, nil)
	return "7." + base64.StdEncoding.EncodeToString(msg)
}

// A V2 account: COSE user key, item keys in both forms, an organization whose
// key comes through the COSE-wrapped private key, and a master key salt that is
// no longer the email address.
func TestOpenV2Vault(t *testing.T) {
	for _, alg := range []int64{coseXChaCha20Poly1305, coseXAES256GCM} {
		fx := buildFixture(t)
		var sr syncResp
		if err := json.Unmarshal(fx.sync, &sr); err != nil {
			t.Fatal(err)
		}
		const salt = "first-address@example.com"
		mk, err := deriveMasterKey(testMaster, salt, sr.Profile)
		if err != nil {
			t.Fatal(err)
		}
		user := symKey{enc: count(1, 32), alg: alg, kid: count(50, 16)}
		item := symKey{enc: count(90, 32), alg: alg, kid: count(60, 16)}
		text := func(s string, k symKey) string { return encCose(t, []byte(s), k, coseContentPaddedText) }

		der, err := decryptSym(sr.Profile.PrivateKey, fx.userKey)
		if err != nil {
			t.Fatal(err)
		}
		sr.Profile.PrivateKey = encCose(t, der, user, 42)
		sr.Profile.Key = encSym(t, padTo(coseKeyBytes(user), 65), stretchMasterKey(mk))
		sr.UserDecryption.MasterPasswordUnlock = &masterPasswordUnlock{Salt: salt}
		long := strings.Repeat("0123456789abcdef", 40) // several padding blocks
		sr.Ciphers = append(sr.Ciphers,
			cipherItem{ID: "v2-plain", Type: cipherTypeLogin, Name: text("v2", user), Login: &loginData{Password: text("direct", user)}},
			cipherItem{ID: "v2-key", Type: cipherTypeLogin, Key: encCose(t, coseKeyBytes(item), user, coseContentKey), Name: text("v2", item), Login: &loginData{Password: text(long, item)}},
			cipherItem{ID: "v2-old-key", Type: cipherTypeLogin, Key: encCose(t, append(count(0, 32), count(32, 32)...), user, "application/x.bitwarden.legacy-key"),
				Name: "", Login: &loginData{Password: encStr(t, "old item key", symKey{enc: count(0, 32), mac: count(32, 32)})}},
		)
		raw, err := json.Marshal(sr)
		if err != nil {
			t.Fatal(err)
		}
		v, err := OpenVault(raw, testMaster)
		if err != nil {
			t.Fatalf("alg %d: %v", alg, err)
		}
		for id, want := range map[string]string{"v2-plain": "direct", "v2-key": long, "v2-old-key": "old item key", fx.orgCID: "org-pass"} {
			if got, err := v.Resolve(id, FieldPassword); err != nil || got != want {
				t.Errorf("alg %d, %s: %q, %v", alg, id, got, err)
			}
		}
		if _, err := OpenVault(raw, "not the master"); err != ErrWrongMaster {
			t.Errorf("alg %d: wrong master password gave %v", alg, err)
		}
	}
}

// Locking wipes the parsed key, so the buffer it was read from must not keep
// a second copy.
func TestCoseKeyBufferWiped(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(sdkXAESKey)
	if err != nil {
		t.Fatal(err)
	}
	k, err := bytesToSymKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, k.enc) {
		t.Error("the key is still in the buffer it came from")
	}
}

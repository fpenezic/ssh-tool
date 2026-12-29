package bitwarden

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Blobs written by Bitwarden's own SDK (its published test vectors).
const (
	sdkSealedKey  = "ytx2yTeNHMbFXIV0Et+PdH12TP6Od/SSJPryvQPqh3xacJI6Z1f3fyRjvNa5mhq/jncIN6KRkv+2j3EaS2D9cA=="
	sdkSealedBlob = `{"format_version":1,"wrapped_cek":"2.lWM2PaWJINJGmKz4FMN8ew==|bZ5qtkbxjniS1098TVzm63IKQOUgffznGkPP9LqvT5i7Y9wLjlhpxAB2h3icZvgGGtlMBWv5I21GnlcNjG830EBFyC+VaaeJtJoslu0+zpo=|jy4zv45oVDgbBV9N+E38I1KKHgMbZ+agJvGgHH+82Ls=","envelope":"g1hHpQEDA3gjYXBwbGljYXRpb24veC5iaXR3YXJkZW4uY2Jvci1wYWRkZWQEUOsIztihvsPzeLfnHjp76pY6AAE4gQI6AAE4gAGhBUzhTmCubZnEmR36ZJtYcUPFbv7gfSbFKNpQVoO/LB0Rc+xusns6bnK5oX972HnKQ6JRX4lYGrHoXxQFU15WJFqEVFR9QJf3wb3UjdVQ9d0aIGZuPr3H+TGr8rNk0UrEDcPsPrLEoEMkPgXqCwpd9aevAJM/6UqnzsqEK4NSBBTT"}`

	sdkLoginKey  = "pQEEAlAPiJuk0g1gP+wJaLiQu5I8AwMEgQQgWCAj4jncSOTYNONjGNiV6dS5cI0dHd2CT+WZd+U4Ico24wQEBAQ="
	sdkLoginBlob = "g1hHpQEDA3gjYXBwbGljYXRpb24veC5iaXR3YXJkZW4uY2Jvci1wYWRkZWQEUA+Im6TSDWA/7AlouJC7kjw6AAE4gQI6AAE4gAGhBUz9wJ+LiuSbPq/KWCdZAvXL/naP/T1Nwq6W5PifCb3wLwRX9GG3+q1E6LyKy4CXFUPTqo6H8zprGTa37Zi+Jim3/B2VUSwU2TWx/tks4w5uSD8kMlGFst3FDp6Z5kIYJqhdU/QTZ+7a7AqSPknMjCqvyQ5uOP+MfXm2K8atZrrudZExbprYD028P0zaJlSZYyshziyZvZ0PRNu3JI/4gAd+HmCL9/xCiraq+d43CSo8JLhcD5OY+2BB3wrjwLGGcmPrSMfMN4/OvYWZhm03bJUli3tLhJ9Q8GWydCyukg2pw7DuQu0BAAM6tMAOOfuRXw/X2cKoH9TWBlstsb8l9ILKJBqWQzn9dIWlphyCq/7bBsUyk9W828e6B7uYJIpkdTXRqmmyWdvgtZXFoDDYnoVBskngsefHtkI4G0CFSnNPO6T69aJHSSDAxwHGZpkoXXA8AYl5WmDcLmj9luODqEnc9GcqPvwHIPG5g8pkWZvO171yJKtj4tiSgjwOYa5b52XePsP6HZvu92Tx2Ttz50ic+NXvvLIhzRb9dGdUaiJtqK+apBl4DYyyU/2BMcDN5YTqCh3C3/dy8LXua52uMy6A8OkGpB/3vWtdIUYgkj7+AJ6iVTTW5fcveG7xk56icr0iBMf66W1EnHXov2/ElzumXoTWJSOl0+kr0FnxLv3JlhJ3cm3k5qQSIpYX19cUyMh+yGAvQ7bmemailRXEeXUbFSFQF78oWciqVOrLtIREaOMK27lM+jcWm9btjsIRxLuyFD5EJBoTgOlA+kZMn4pFWz2AEywVloyeXTBzNSnuUF7CiXorG5V3XGm9sPubbibQkqjMt4y0oFtngqHXKnKfvSUZ5+o6lhYOGYNK2TiBIJgAXMB8Sfo1J/45zWtKSKWsa2mdKGQ9tm8Kr+O/8I0zegdrWyUS7kYwDzKJj1TGxRQLVLwgzNYCK+oXvmpkC2KIQ/lPg+/zMVW7w9WpycDiC5EacgEedlXdSA5dtiA2RlHnBrK764JJ1PPAGFtUn3lwbsae"

	sdkSSHKey  = "pQEEAlBqlZpO8adnuQ/yGgGMfkzFAwMEgQQgWCD55+AbYHk2ymJGpP0aMwzUVGg2Yt6ZJuPA5o4aLWexrAQEBAQ="
	sdkSSHBlob = "g1hHpQEDA3gjYXBwbGljYXRpb24veC5iaXR3YXJkZW4uY2Jvci1wYWRkZWQEUGqVmk7xp2e5D/IaAYx+TMU6AAE4gQI6AAE4gAGhBUwJ4TzekCspCMVPjshZAUtpSZuvn2qgDLC1A0ZWiO4cxKJ/I1Xo1dMeqXpMPwBtXmV/wiOe9korAocRWsDM52BwEHJEXQa1hOi70IlD6y4awMjUgjoNNtRqgr4MHRjcs/muGA7OL6GDiZZJMBM7coRY21jtIDu8Iedcf0ExsrSAWJ0KcNAZCRzs99fAY9F2bBBZfxdKulRL9sfVp+ClgWjXTpPHyX1Rj22G+IiA4a+mL6H8Ofv898HTUH8ia7jyoloT/1ZiQZk5Ma1OLz/viy8HIgbF5G66bJTCDoggDZyW27x8Uz1NKAsxXh0XbwRCGXTZqTyE6O4jP6lEaDj/K9kVxsYXAY4GzlfIiL3Ui3WzPDHxNhJ0vBZne1lL8/XMeDM1PDWrnx8iqSW7W/Nj54QZ5aBeTehoOLziNH7gkNH3VUp1gsGyFwmwTq399GqeP5uFEfv8I3LXP4wW"
)

func blobKey(t *testing.T, b64 string) symKey {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	k, err := bytesToSymKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func openEnvelope(t *testing.T, key, envelope string) *cipherItem {
	t.Helper()
	msg, err := base64.StdEncoding.DecodeString(envelope)
	if err != nil {
		t.Fatal(err)
	}
	plain, _, err := decryptCose(msg, blobKey(t, key))
	if err != nil {
		t.Fatal(err)
	}
	it, err := parseBlobItem(plain)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestBlobSDKItems(t *testing.T) {
	login := openEnvelope(t, sdkLoginKey, sdkLoginBlob)
	want := &cipherItem{
		Name:   "Test Login",
		Login:  &loginData{Username: "testuser@example.com", Password: "p@ssw0rd123", Totp: "otpauth://totp/test?secret=JBSWY3DPEHPK3PXP"},
		Fields: []fieldData{{Name: "Custom Field", Value: "custom-value"}},
	}
	if !reflect.DeepEqual(login, want) {
		t.Errorf("login: %+v", login)
	}
	key := openEnvelope(t, sdkSSHKey, sdkSSHBlob)
	if key.Name != "Test SSH Key" || key.SSHKey == nil || !strings.HasPrefix(key.SSHKey.PrivateKey, "-----BEGIN OPENSSH PRIVATE KEY-----\n") {
		t.Errorf("ssh key: %+v", key)
	}
}

// A vault with an item saved as a blob beside the ones saved field by field.
func TestBlobInVault(t *testing.T) {
	fx := buildFixture(t)
	var sr syncResp
	if err := json.Unmarshal(fx.sync, &sr); err != nil {
		t.Fatal(err)
	}
	itemKey := blobKey(t, sdkSealedKey)
	loginKey, err := base64.StdEncoding.DecodeString(sdkLoginKey)
	if err != nil {
		t.Fatal(err)
	}
	str := func(s string) json.RawMessage {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	login, err := json.Marshal(sealedBlob{FormatVersion: 1, WrappedKey: encSym(t, loginKey, itemKey), Envelope: sdkLoginBlob})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := encSym(t, append(append([]byte{}, itemKey.enc...), itemKey.mac...), fx.userKey)
	sr.Ciphers[0].Data = json.RawMessage(`{"name":"what older servers repeat here"}`)
	sr.Ciphers = append(sr.Ciphers,
		cipherItem{ID: "note", Type: cipherTypeSecureNote, Key: wrapped, Data: str(sdkSealedBlob)},
		cipherItem{ID: "login", Type: cipherTypeLogin, Key: wrapped, Data: str(string(login)),
			Attachments: []attachmentRef{{FileName: encStr(t, "notes.txt", itemKey)}}},
		cipherItem{ID: "newer", Type: cipherTypeLogin, Key: wrapped, Data: str(`{"format_version":2}`)},
	)
	raw, err := json.Marshal(sr)
	if err != nil {
		t.Fatal(err)
	}
	v, err := OpenVault(raw, testMaster)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, field, want string }{
		{fx.personalCID, FieldPassword, "personal-pass"},
		{"login", FieldPassword, "p@ssw0rd123"},
		{"login", FieldUsername, "testuser@example.com"},
		{"login", FieldTotp, "otpauth://totp/test?secret=JBSWY3DPEHPK3PXP"},
		{"login", "custom field", "custom-value"},
	} {
		if got, err := v.Resolve(c.id, c.field); err != nil || got != c.want {
			t.Errorf("%s %s: %q, %v", c.id, c.field, got, err)
		}
	}
	if _, err := v.Resolve("note", FieldPassword); err != ErrFieldEmpty {
		t.Errorf("a note's password: %v", err)
	}
	if _, err := v.Resolve("newer", FieldPassword); err == nil || !strings.Contains(err.Error(), "newer format") {
		t.Errorf("newer format: %v", err)
	}
	seen := map[string]CipherInfo{}
	for _, c := range browse(t, v)[0].Ciphers {
		seen[c.ID] = c
	}
	l := seen["login"]
	if l.Name != "Test Login" || l.Username != "testuser@example.com" || !l.HasPassword || !l.HasTotp ||
		!reflect.DeepEqual(l.CustomKeys, []string{"Custom Field"}) || !reflect.DeepEqual(l.Attachments, []string{"notes.txt"}) {
		t.Errorf("browse login: %+v", l)
	}
	if seen["note"].Name != "Test Cipher" {
		t.Errorf("browse note: %+v", seen["note"])
	}
	if seen["newer"].Name != "<locked>" {
		t.Errorf("browse newer: %+v", seen["newer"])
	}
}

// A message that is not marked as a vault item is refused, although its key fits.
func TestBlobWrongKind(t *testing.T) {
	key := blobKey(t, sdkXAESKey)
	raw, err := base64.StdEncoding.DecodeString(sdkXAESKey)
	if err != nil {
		t.Fatal(err)
	}
	itemKey := symKey{enc: count(0, 32), mac: count(32, 32)}
	msg := strings.TrimPrefix(encCose(t, []byte{0xa0, 0x01}, key, coseContentPaddedCBOR), "7.")
	_, err = openBlob(&sealedBlob{FormatVersion: 1, WrappedKey: encSym(t, raw, itemKey), Envelope: msg}, itemKey)
	if err == nil || !strings.Contains(err.Error(), "not a vault item") {
		t.Fatalf("got %v", err)
	}
}

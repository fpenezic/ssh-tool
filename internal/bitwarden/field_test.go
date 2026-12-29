package bitwarden

import "testing"

// A custom field picked in the list is that field, also when it is called like
// one of the item's own: never the item's code secret or login password.
func TestCustomFieldNamedLikeAnOwnOne(t *testing.T) {
	f := buildFixture(t)
	fld := func(n, v string) fieldData {
		return fieldData{Name: encStr(t, n, f.userKey), Value: encStr(t, v, f.userKey)}
	}
	addCiphers(t, &f, cipherItem{ID: "c-names", Type: 1, Name: encStr(t, "names", f.userKey),
		Login: &loginData{Username: encStr(t, "root", f.userKey), Password: encStr(t, "own-pw", f.userKey), Totp: encStr(t, "SEED", f.userKey)},
		Fields: []fieldData{fld("TOTP", "custom-totp"), fld("Password", "custom-pw"), fld("username", "custom-user"),
			fld("PrivateKey", "custom-key"), fld("custom:x", "custom-x"), fld("API key", "custom-api"), {Name: encStr(t, "Linked", f.userKey), Type: 3}}})
	// Saved before, from a linked field: the item's own.
	addCiphers(t, &f, cipherItem{ID: "c-link", Type: 1, Name: encStr(t, "link", f.userKey), Login: &loginData{Password: encStr(t, "own-pw", f.userKey)},
		Fields: []fieldData{{Name: encStr(t, "Password", f.userKey), Type: 3}}})
	v, err := OpenVault(f.sync, testMaster)
	if err != nil {
		t.Fatal(err)
	}
	var picked []string
	for _, g := range browse(t, v) {
		for _, c := range g.Ciphers {
			if c.ID == "c-names" {
				picked = c.CustomKeys
			}
		}
	}
	want := []string{"custom-totp", "custom-pw", "custom-user", "custom-key", "custom-x", "custom-api"}
	if len(picked) != len(want) {
		t.Fatalf("listed %q", picked)
	}
	for i, ref := range picked {
		if got, err := v.Resolve("c-names", ref); err != nil || got != want[i] {
			t.Errorf("%q gives %q, %v; want %q", ref, got, err, want[i])
		}
	}
	// As saved before the list told them apart: the spelling did.
	for ref, want := range map[string]string{"TOTP": "custom-totp", "Password": "custom-pw", "totp": "custom-totp",
		"password": "own-pw", "": "own-pw", "username": "root", "api KEY": "custom-api", "custom:x": "custom-x", FieldTotp: "SEED"} {
		if got, err := v.Resolve("c-names", ref); err != nil || got != want {
			t.Errorf("saved %q gives %q, %v; want %q", ref, got, err, want)
		}
	}
	if got, err := v.Resolve("c-link", "Password"); err != nil || got != "own-pw" {
		t.Errorf("linked Password gives %q, %v", got, err)
	}
	// Without such a custom field, one's own by any spelling, but never the
	// code secret: that is only for the code itself.
	if got, _ := v.Resolve(f.personalCID, "Password"); got != "personal-pass" {
		t.Errorf("Password gives %q", got)
	}
	addCiphers(t, &f, cipherItem{ID: "c-otp", Type: 1, Name: encStr(t, "otp", f.userKey), Login: &loginData{Totp: encStr(t, "SEED", f.userKey)}})
	if v, err = OpenVault(f.sync, testMaster); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Resolve("c-otp", "totp"); err != ErrFieldEmpty {
		t.Errorf("totp gives %q, %v", got, err)
	}
}

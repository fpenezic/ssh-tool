package bitwarden

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

// Newer clients save an item as one sealed blob instead of a value per field:
// the item's Data holds a one-time key, wrapped by the item key, and a COSE
// message with the whole item as CBOR.

// sealedBlob is that Data string. Older items have other JSON there, or an
// object, always without a format_version.
type sealedBlob struct {
	FormatVersion int    `json:"format_version"`
	WrappedKey    string `json:"wrapped_cek"`
	Envelope      string `json:"envelope"`
}

// COSE headers that say what a blob is, so that a message made for something
// else is not taken for an item.
const (
	coseHdrObject  = -80002
	coseHdrContent = -80001

	coseObjectDataEnvelope = 2
	coseContentVaultItem   = 1
	coseContentPaddedCBOR  = "application/x.bitwarden.cbor-padded"
)

// blobOf returns the item's sealed blob, nil for an item with a value per field.
func blobOf(c *cipherItem) *sealedBlob {
	var s string
	if len(c.Data) == 0 || json.Unmarshal(c.Data, &s) != nil {
		return nil
	}
	var b sealedBlob
	if json.Unmarshal([]byte(s), &b) != nil || b.FormatVersion == 0 {
		return nil
	}
	return &b
}

// openBlob decrypts a blob into an item whose fields are plain text.
func openBlob(b *sealedBlob, itemKey symKey) (*cipherItem, error) {
	if b.FormatVersion != 1 {
		return nil, fmt.Errorf("bitwarden: item saved in a newer format (%d)", b.FormatVersion)
	}
	key, err := decryptToSymKey(b.WrappedKey, itemKey)
	if err != nil {
		return nil, fmt.Errorf("bitwarden: item content key: %w", err)
	}
	defer key.zero()
	msg, err := base64.StdEncoding.DecodeString(b.Envelope)
	if err != nil {
		return nil, fmt.Errorf("bitwarden: item content: %w", err)
	}
	plain, hdr, err := decryptCose(msg, key)
	if err != nil {
		return nil, err
	}
	if hdr[int64(coseHdrObject)] != int64(coseObjectDataEnvelope) ||
		hdr[int64(coseHdrContent)] != int64(coseContentVaultItem) ||
		hdr[int64(coseHdrContentType)] != coseContentPaddedCBOR {
		return nil, errors.New("bitwarden: item content is not a vault item")
	}
	return parseBlobItem(plain)
}

func parseBlobItem(cbor []byte) (*cipherItem, error) {
	v, err := decodeCBOR(cbor)
	if err != nil {
		return nil, err
	}
	top := cborMap(v)
	if ver := top.str("version"); ver != "1" {
		return nil, fmt.Errorf("bitwarden: item saved in a newer format (%q)", ver)
	}
	content := cborMap(top["content"])
	data := cborMap(content["typeData"])
	it := &cipherItem{Name: content.str("name")}
	switch data.str("type") {
	case "login":
		it.Login = &loginData{Username: data.str("username"), Password: data.str("password"), Totp: data.str("totp")}
	case "sshKey":
		it.SSHKey = &sshKeyData{PrivateKey: data.str("privateKey"), PublicKey: data.str("publicKey"), KeyFingerprint: data.str("fingerprint")}
	}
	fields, _ := content["fields"].([]any)
	for _, f := range fields {
		m := cborMap(f)
		it.Fields = append(it.Fields, fieldData{Name: m.str("name"), Value: m.str("value")})
	}
	return it, nil
}

// cborObj is a decoded map; a missing or null entry reads as empty.
type cborObj map[any]any

func cborMap(v any) cborObj {
	m, _ := v.(map[any]any)
	return m
}

func (o cborObj) str(name string) string {
	s, _ := o[name].(string)
	return s
}

// openItem is an item ready to be read, however it was saved.
type openItem struct {
	*cipherItem
	key   symKey
	own   bool // key was unwrapped for this item, the user / org keys are borrowed
	plain bool // the fields are plain text already
}

// open unwraps what is needed to read an item. The caller closes it.
func (v *Vault) open(c *cipherItem) (*openItem, error) {
	key, err := v.keyFor(c)
	if err != nil {
		return nil, err
	}
	o := &openItem{cipherItem: c, key: key, own: c.Key != ""}
	if b := blobOf(c); b != nil {
		it, err := openBlob(b, key)
		if err != nil {
			o.close()
			return nil, err
		}
		o.cipherItem, o.plain = it, true
	}
	return o, nil
}

func (o *openItem) close() {
	if o.own {
		o.key.zero()
	}
}

// text reads one of the item's fields.
func (o *openItem) text(s string) (string, error) {
	if o.plain {
		return s, nil
	}
	return decStr(s, o.key)
}

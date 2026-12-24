package bitwarden

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// Accounts with Bitwarden's newer (V2) encryption: keys are COSE_Key maps and
// encrypted values are COSE_Encrypt0 messages (EncString type 7), RFC 9052.
// Only reading is implemented.

// Content-encryption algorithms, as COSE numbers them. The negative
// five-digit ones are Bitwarden's private-use values.
const (
	coseA256GCM           = 3
	coseXChaCha20Poly1305 = -70000
	coseXAES256GCM        = -70010
	coseAESCBCHMAC        = -70011
)

// COSE header and key labels, and the content types that change how a
// plaintext is read.
const (
	coseHdrAlg         = 1
	coseHdrContentType = 3
	coseHdrKeyID       = 4
	coseHdrIV          = 5

	coseKeyKty       = 1
	coseKeyKid       = 2
	coseKeyAlg       = 3
	coseKeyK         = -1
	coseKtySymmetric = 4

	coseContentKey        = 101 // CoAP content format application/cose-key
	coseContentPaddedText = "application/x.bitwarden.utf8-padded"
)

// decryptCose opens a COSE_Encrypt0 message with a key of the algorithm the
// message names, and returns the plaintext, without its padding, and the
// authenticated headers.
func decryptCose(msg []byte, key symKey) (plain []byte, hdr map[any]any, err error) {
	v, err := decodeCBOR(msg)
	if err != nil {
		return nil, nil, err
	}
	parts, ok := v.([]any)
	if !ok || len(parts) != 3 {
		return nil, nil, errors.New("bitwarden: not a COSE_Encrypt0 message")
	}
	protected, ok1 := parts[0].([]byte)
	unprotected, ok2 := parts[1].(map[any]any)
	ct, ok3 := parts[2].([]byte)
	if !ok1 || !ok2 || !ok3 {
		return nil, nil, errors.New("bitwarden: malformed COSE_Encrypt0 message")
	}
	hv, err := decodeCBOR(protected)
	if err != nil {
		return nil, nil, err
	}
	hdr, ok = hv.(map[any]any)
	if !ok {
		return nil, nil, errors.New("bitwarden: malformed COSE header")
	}
	alg, ok := hdr[int64(coseHdrAlg)].(int64)
	if !ok {
		return nil, nil, errors.New("bitwarden: COSE message names no algorithm")
	}
	// The key decides, not the message: a value must not be able to choose
	// what its key is used for.
	if alg != key.coseAlg() {
		return nil, nil, fmt.Errorf("bitwarden: value encrypted with algorithm %d, the key is for %d", alg, key.coseAlg())
	}
	if kid, ok := hdr[int64(coseHdrKeyID)].([]byte); ok && len(key.kid) > 0 && !hmac.Equal(kid, key.kid) {
		return nil, nil, errors.New("bitwarden: value encrypted with another key")
	}
	iv, _ := unprotected[int64(coseHdrIV)].([]byte)

	plain, err = openAEAD(alg, key, iv, ct, encStructure(protected))
	if err != nil {
		return nil, nil, err
	}
	switch hdr[int64(coseHdrContentType)] {
	case coseContentPaddedText, coseContentPaddedCBOR:
		if plain, err = unpadBytes(plain); err != nil {
			return nil, nil, err
		}
	}
	return plain, hdr, nil
}

// encStructure is the additional data of a COSE_Encrypt0 message: the
// protected header, bound to this kind of message (RFC 9052, 5.3).
func encStructure(protected []byte) []byte {
	const context = "Encrypt0"
	out := []byte{0x83, 0x60 | byte(len(context))}
	out = append(out, context...)
	switch n := len(protected); {
	case n < 24:
		out = append(out, 0x40|byte(n))
	case n < 1<<8:
		out = append(out, 0x58, byte(n))
	case n < 1<<16:
		out = binary.BigEndian.AppendUint16(append(out, 0x59), uint16(n))
	default:
		out = binary.BigEndian.AppendUint32(append(out, 0x5a), uint32(n))
	}
	out = append(out, protected...)
	return append(out, 0x40) // no external data
}

func openAEAD(alg int64, key symKey, iv, ct, aad []byte) ([]byte, error) {
	if alg == coseAESCBCHMAC {
		return openCBCHMAC(key, iv, ct, aad)
	}
	var aead cipher.AEAD
	var err error
	switch alg {
	case coseXChaCha20Poly1305:
		aead, err = chacha20poly1305.NewX(key.enc)
	case coseA256GCM:
		aead, err = newGCM(key.enc)
	case coseXAES256GCM:
		if len(iv) != 24 {
			return nil, errors.New("bitwarden: wrong nonce length")
		}
		var sub []byte
		if sub, err = xaesKey(key.enc, iv[:12]); err == nil {
			aead, err = newGCM(sub)
			iv = iv[12:]
		}
	default:
		return nil, fmt.Errorf("bitwarden: unsupported algorithm %d", alg)
	}
	if err != nil {
		return nil, err
	}
	if len(iv) != aead.NonceSize() {
		return nil, errors.New("bitwarden: wrong nonce length")
	}
	plain, err := aead.Open(nil, iv, ct, aad)
	if err != nil {
		return nil, errors.New("bitwarden: decryption failed (wrong key or tampered data)")
	}
	return plain, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// xaesKey derives the AES-256-GCM key of an XAES-256-GCM message from the
// first half of its nonce (c2sp.org/XAES-256-GCM).
func xaesKey(key, nonce []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	// The CMAC subkey K1: the encrypted zero block, doubled in GF(2^128).
	var k1 [aes.BlockSize]byte
	block.Encrypt(k1[:], k1[:])
	var carry byte
	for i := len(k1) - 1; i >= 0; i-- {
		next := k1[i] >> 7
		k1[i] = k1[i]<<1 | carry
		carry = next
	}
	k1[len(k1)-1] ^= carry * 0x87

	out := make([]byte, 0, 2*aes.BlockSize)
	for counter := byte(1); counter <= 2; counter++ {
		m := append([]byte{0, counter, 'X', 0}, nonce...)
		for i := range m {
			m[i] ^= k1[i]
		}
		block.Encrypt(m, m)
		out = append(out, m...)
	}
	return out, nil
}

// openCBCHMAC is Bitwarden's AES-CBC + HMAC with additional data: how a key of
// the older encryption opens a COSE message.
func openCBCHMAC(key symKey, iv, ct, aad []byte) ([]byte, error) {
	if len(key.mac) == 0 || len(iv) != aes.BlockSize || len(ct) < sha256.Size {
		return nil, errors.New("bitwarden: malformed AES-CBC message")
	}
	data, mac := ct[:len(ct)-sha256.Size], ct[len(ct)-sha256.Size:]
	h := hmac.New(sha256.New, key.mac)
	h.Write([]byte("bitwarden.aes256-cbc-hmac-sha256-aead.v1"))
	h.Write(iv)
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(data))))
	h.Write(data)
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(aad))))
	h.Write(aad)
	if !hmac.Equal(h.Sum(nil), mac) {
		return nil, errors.New("bitwarden: decryption failed (wrong key or tampered data)")
	}
	return decryptCBC(key.enc, iv, data)
}

// parseCoseKey reads a symmetric COSE_Key.
func parseCoseKey(b []byte) (symKey, error) {
	defer clear(b) // the parts are copied out: wiping the key must not leave this one
	v, err := decodeCBOR(b)
	if err != nil {
		return symKey{}, err
	}
	m, ok := v.(map[any]any)
	if !ok || m[int64(coseKeyKty)] != int64(coseKtySymmetric) {
		return symKey{}, errors.New("bitwarden: not a symmetric COSE key")
	}
	alg, _ := m[int64(coseKeyAlg)].(int64)
	k, _ := m[int64(coseKeyK)].([]byte)
	kid, _ := m[int64(coseKeyKid)].([]byte)
	want := 32
	switch alg {
	case coseXChaCha20Poly1305, coseXAES256GCM, coseA256GCM:
	case coseAESCBCHMAC:
		want = 64
	default:
		return symKey{}, fmt.Errorf("bitwarden: unsupported key algorithm %d", alg)
	}
	if len(k) != want {
		return symKey{}, fmt.Errorf("bitwarden: unexpected key length %d", len(k))
	}
	if alg == coseAESCBCHMAC {
		return symKey{enc: k[:32], mac: k[32:], kid: kid}, nil
	}
	return symKey{enc: k, alg: alg, kid: kid}, nil
}

// unpadBytes removes the padding of a V2 text or key: the last N bytes all
// have the value N, with no block size to bound N.
func unpadBytes(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("bitwarden: empty plaintext")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > len(b) {
		return nil, errors.New("bitwarden: bad padding")
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errors.New("bitwarden: bad padding")
		}
	}
	return b[:len(b)-n], nil
}

// decodeCBOR reads one CBOR item that fills b: the integers, strings, arrays,
// maps, booleans and nulls that COSE and the items are made of, with definite
// lengths. Integers come back as
// int64, byte strings as []byte (copied), maps as map[any]any with integer
// and text keys.
func decodeCBOR(b []byte) (any, error) {
	d := cborReader{b: b}
	v, err := d.item(0)
	if err != nil {
		return nil, err
	}
	if len(d.b) != 0 {
		return nil, errCBOR
	}
	return v, nil
}

var errCBOR = errors.New("bitwarden: malformed CBOR")

type cborReader struct{ b []byte }

// head reads an item's type and its argument.
func (d *cborReader) head() (major byte, arg uint64, err error) {
	if len(d.b) == 0 {
		return 0, 0, errCBOR
	}
	major, info := d.b[0]>>5, d.b[0]&0x1f
	d.b = d.b[1:]
	if info < 24 {
		return major, uint64(info), nil
	}
	if info > 27 || major == 7 { // reserved, an indefinite length, or a float
		return 0, 0, errCBOR
	}
	n := 1 << (info - 24)
	if len(d.b) < n {
		return 0, 0, errCBOR
	}
	for _, c := range d.b[:n] {
		arg = arg<<8 | uint64(c)
	}
	d.b = d.b[n:]
	return major, arg, nil
}

func (d *cborReader) item(depth int) (any, error) {
	if depth > 16 {
		return nil, errCBOR
	}
	major, arg, err := d.head()
	if err != nil {
		return nil, err
	}
	// Every element takes at least a byte, so what is left bounds a length.
	if major >= 2 && major <= 5 && arg > uint64(len(d.b)) {
		return nil, errCBOR
	}
	switch major {
	case 0, 1:
		if arg > 1<<62 {
			return nil, errCBOR
		}
		if major == 1 {
			return -1 - int64(arg), nil
		}
		return int64(arg), nil
	case 2, 3:
		s := d.b[:arg]
		d.b = d.b[arg:]
		if major == 3 {
			return string(s), nil
		}
		return append([]byte{}, s...), nil
	case 4:
		out := make([]any, 0, min(arg, 64)) // arg is only a claim, nested arrays would add up
		for ; arg > 0; arg-- {
			v, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 5:
		out := map[any]any{}
		for ; arg > 0; arg-- {
			k, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, errCBOR
			}
			if _, dup := out[k]; dup {
				return nil, errCBOR
			}
			if out[k], err = d.item(depth + 1); err != nil {
				return nil, err
			}
		}
		return out, nil
	case 7:
		switch arg {
		case 20, 21:
			return arg == 21, nil
		case 22:
			return nil, nil
		}
	}
	return nil, errCBOR // tags, floats: none in these messages
}

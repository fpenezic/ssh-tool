package main

// One-time codes from the external password managers: a credential that
// points at a Bitwarden / KeePass item also carries that item's TOTP secret,
// so the ssh layer can answer a keyboard-interactive "Verification code"
// question itself (internal/ssh kiAutofill).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"ssh-tool/internal/bitwarden"
	"ssh-tool/internal/keepass"
	"ssh-tool/internal/store"
	"ssh-tool/internal/totp"
)

// externalTOTPSecret backs sshlayer.TOTPSecretHook. "" when the credential
// is not external, the item has no TOTP, or the backend cannot be read: the
// user is then asked for the code as before.
func (a *App) externalTOTPSecret(ctx context.Context, cred *store.CredentialRef) string {
	s, _ := a.externalTOTPSecretErr(ctx, cred)
	return s
}

// externalTOTPSecretErr is externalTOTPSecret with the reason the item
// could not be read (store not registered, out of reach, item gone), for a
// login prompt to show. An item that is read but has no TOTP is "", nil.
func (a *App) externalTOTPSecretErr(ctx context.Context, cred *store.CredentialRef) (string, error) {
	if cred == nil {
		return "", nil
	}
	if ref := store.ParseBitwardenRef(cred.Config); ref != nil && a.bitwarden != nil {
		r := *ref
		r.Field = bitwarden.FieldTotp
		s, fresh, err := a.bitwarden.ResolveCtx(ctx, r)
		if errors.Is(err, bitwarden.ErrFieldEmpty) {
			return "", nil
		}
		if err == nil {
			a.noteOldCopy(cred, string(fresh))
		}
		return s, err
	}
	if ref := store.ParseKeepassRef(cred.Config); ref != nil && a.keepass != nil {
		var readErr error
		get := func(field string) string {
			r := *ref
			r.Field = field
			s, fresh, err := a.keepass.ResolveText(r) // not an attachment called otp
			if err != nil {
				// A blank or absent optional field is "no TOTP here", not a
				// read failure; the database or entry being unreadable is.
				var missing *keepass.FieldMissingError
				if readErr == nil && !errors.Is(err, keepass.ErrFieldEmpty) && !errors.As(err, &missing) {
					readErr = err
				}
				return ""
			}
			a.noteOldCopy(cred, string(fresh))
			return s
		}
		// KeePassXC keeps an otpauth URI in "otp"; KeePass 2 has its own fields.
		if s := get("otp"); s != "" {
			return s, nil
		}
		if s := totp.FromKeePassFields(get); s != "" {
			return s, nil
		}
		return "", readErr
	}
	return "", nil
}

// TotpCode is the current one-time code of a credential's external item.
type TotpCode struct {
	Code      string `json:"code"`
	Remaining int    `json:"remaining"` // seconds the code stays valid
}

// CredentialsTotpCode returns the current code for a Bitwarden / KeePass
// credential whose item carries a TOTP secret. Audited like a reveal.
func (a *App) CredentialsTotpCode(id string) (*TotpCode, error) {
	cred, err := a.db.GetCredential(id)
	if err != nil {
		return nil, err
	}
	secret := a.externalTOTPSecret(context.Background(), cred)
	if secret == "" {
		return nil, fmt.Errorf("this item has no one-time code (TOTP) set")
	}
	sp, err := totp.Parse(secret)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	a.recordAudit("credential.totp", id, nil)
	return &TotpCode{Code: sp.Code(now), Remaining: sp.Remaining(now)}, nil
}

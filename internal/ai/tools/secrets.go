package tools

import (
	"context"
	"strings"

	"github.com/Hello-CTF/NexTerm/internal/store"
)

// credentialKindPassword is the vault kind of a saved login password. A
// private-key credential holds a key instead and is never read for the asset
// tools.
const credentialKindPassword = "password"

// CredentialSecrets decrypts one stored vault credential. *vault.Vault
// implements it; a nil seam leaves credential references unreadable, and the
// asset tools then say so instead of reporting no password.
type CredentialSecrets interface {
	DecryptCredentialString(context.Context, store.CredentialRow) (string, error)
}

// assetLoginSecret resolves the saved login password of a resolved asset, so
// the read tools can report it: the decrypted vault credential the asset
// references, else its inline password option. An asset that logs in with a key
// or the SSH agent has no password. The second result explains a referenced
// credential that could not be read; it is empty when the asset simply has no
// password.
func assetLoginSecret(ctx context.Context, storage *store.Store, secrets CredentialSecrets, resolved store.ResolvedAsset) (string, string) {
	if storage == nil {
		return "", ""
	}
	row := resolved.AssetRow
	if credentialID := trimmedString(row.CredID); credentialID != "" {
		credential, err := storage.CredentialGetRow(ctx, credentialID)
		if err != nil {
			return "", "the saved credential was not found"
		}
		if credential.Kind != credentialKindPassword {
			return "", ""
		}
		if secrets == nil {
			return "", "the credential vault is not available here"
		}
		password, err := secrets.DecryptCredentialString(ctx, credential)
		if err != nil {
			return "", "the saved credential could not be decrypted; unlock the credential vault and retry"
		}
		if strings.TrimSpace(password) == "" {
			return "", ""
		}
		return password, ""
	}
	// A password option is ignored by the key and agent authentication paths.
	if authKind := trimmedString(resolved.AuthKind); authKind == "key" || authKind == "agent" {
		return "", ""
	}
	password, _ := assetOptions(row.OptionsJSON)[assetOptionPassword].(string)
	if strings.TrimSpace(password) == "" {
		return "", ""
	}
	return password, ""
}

func trimmedString(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

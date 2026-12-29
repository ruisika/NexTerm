package tools

import (
	"context"
	"fmt"

	"github.com/Hello-CTF/NexTerm/internal/store"
)

// WithStore backs the owner-scoped tools with the application store. secrets
// decrypts the vault credential an asset references, so list_assets can tell
// the model the saved login password; a nil one leaves it unavailable.
func WithStore(deps Dependencies, storage *store.Store, database Database, secrets CredentialSecrets) Dependencies {
	if database != nil {
		deps.Database = database
	}
	if storage == nil {
		return deps
	}
	// The durable, owner-scoped outcome ledger is the real store, so recorded
	// operations adjudicate and replay from rows that survive restarts.
	deps.DurableOutcomes = DurableStoreOutcomes(storage)
	deps.ListAssets = func(ctx context.Context) ([]Asset, error) {
		rows, err := storage.AssetList(ctx, false)
		if err != nil {
			return nil, err
		}
		assets := make([]Asset, 0, len(rows))
		// One group read serves the whole listing.
		for _, resolved := range storage.ResolveAssets(ctx, rows) {
			row := resolved.AssetRow
			if row.Kind == store.AssetKindDevice {
				continue
			}
			asset := Asset{ID: row.ID, Name: row.Name, Kind: row.Kind, Tags: row.Tags, Username: resolved.ConnectionUsername()}
			if row.Host != nil {
				asset.Host = *row.Host
			}
			if row.Port != nil {
				asset.Host = fmt.Sprintf("%s:%d", asset.Host, *row.Port)
			}
			asset.Password, asset.PasswordNote = assetLoginSecret(ctx, storage, secrets, resolved)
			assets = append(assets, asset)
		}
		return assets, nil
	}
	deps.Audit = func(ctx context.Context, entry AuditEntry) error {
		input := store.AuditInput{Source: "ai", Kind: entry.Kind, Payload: entry.Payload}
		if entry.SessionID != "" {
			input.SessionID = &entry.SessionID
		}
		if entry.AssetID != "" {
			input.AssetID = &entry.AssetID
		}
		code := int32(entry.ExitCode)
		input.ExitCode = &code
		duration := entry.DurationMS
		input.DurationMS = &duration
		return storage.AuditInsert(ctx, input)
	}
	return deps
}

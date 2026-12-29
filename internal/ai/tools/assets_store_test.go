package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Hello-CTF/NexTerm/internal/ai/guard"
	"github.com/Hello-CTF/NexTerm/internal/ipc"
	"github.com/Hello-CTF/NexTerm/internal/store"
)

func openToolsStore(t *testing.T) *store.Store {
	t.Helper()
	database, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "assets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func seedStoreAsset(t *testing.T, ctx context.Context, database *store.Store, credentialID string) store.AssetRow {
	t.Helper()
	host, user, port := "10.1.1.1", "root", int32(22)
	row, err := database.AssetCreate(ctx, store.AssetInput{
		Kind: "ssh", Name: "prod-db", Host: &host, Port: &port, Username: &user, CredID: &credentialID,
		OptionsJSON: `{"password":"` + seededSecret + `","proxyCommand":"ssh -W %h:%p jump","terminalMode":"auto","env":{"TOKEN":"` + seededSecret + `"}}`,
		Tags:        "prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func seedCredential(t *testing.T, ctx context.Context, database *store.Store, id string) {
	t.Helper()
	if _, err := database.CredentialPut(ctx, store.CredentialInput{ID: id, Name: id, Kind: "password", Nonce: []byte("nonce"), Blob: []byte(seededSecret)}); err != nil {
		t.Fatal(err)
	}
}

// fakeCredentialSecrets stands in for the vault: only the listed credentials
// decrypt, so a test can model a locked or corrupt credential too.
type fakeCredentialSecrets map[string]string

func (f fakeCredentialSecrets) DecryptCredentialString(_ context.Context, row store.CredentialRow) (string, error) {
	if value, ok := f[row.ID]; ok {
		return value, nil
	}
	return "", errors.New("the credential cannot be decrypted")
}

func storeConsole(t *testing.T, database *store.Store, ctx context.Context, changed func(context.Context)) (*Registry, context.Context) {
	t.Helper()
	return NewRegistry(Dependencies{Assets: NewStoreAssetAdmin(database, nil, changed)}), ctx
}

func TestStoreAssetReadsUseConnectionDefaults(t *testing.T) {
	ctx := t.Context()
	database := openToolsStore(t)
	seedCredential(t, ctx, database, "group-password")
	group, err := database.GroupCreate(ctx, store.GroupInput{
		Name: "servers", Defaults: &store.GroupDefaults{Username: "deploy", AuthKind: "password", CredID: "group-password"},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(WithStore(Dependencies{Assets: NewStoreAssetAdmin(database, nil, nil)}, database, nil, nil))
	explicit := "operator"
	for _, tc := range []struct {
		input store.AssetInput
		user  string
	}{
		{store.AssetInput{Name: "edge", Kind: "ssh", GroupID: &group.ID, OptionsJSON: `{"username":"unused"}`}, "deploy"},
		{store.AssetInput{Name: "windows", Kind: "winrm", GroupID: &group.ID, Username: &explicit}, explicit},
		{store.AssetInput{Name: "container", Kind: "docker", OptionsJSON: `{"username":"builder"}`}, "builder"},
		{store.AssetInput{Name: "backup", Kind: "ssh"}, "root"},
	} {
		t.Run(tc.input.Name, func(t *testing.T) {
			row, err := database.AssetCreate(ctx, tc.input)
			if err != nil {
				t.Fatal(err)
			}
			list := registry.Execute(ctx, "job", consoleScope, p1Call("l", "list_assets", `{"query":"`+tc.user+`"}`), nil)
			if !list.OK || !strings.Contains(list.Text, row.ID) || !strings.Contains(list.Text, tc.user) {
				t.Fatalf("list_assets = %+v", list)
			}
			get := registry.Execute(ctx, "job", consoleScope, p1Call("g", "asset_get", `{"asset_id":"`+row.ID+`"}`), nil)
			if !get.OK || !strings.Contains(get.Text, "username: "+tc.user) || !strings.Contains(get.Text, "version: "+itoa(row.UpdatedAt)) {
				t.Fatalf("asset_get = %+v", get)
			}
			for _, text := range []string{list.Text, get.Text} {
				if strings.Contains(text, seededSecret) || strings.Contains(text, "group-password") {
					t.Fatalf("read leaked credential data: %q", text)
				}
			}
			if row.GroupID == nil {
				return
			}
			if !strings.Contains(get.Text, "auth_kind: password") || !strings.Contains(get.Text, "credential: set") {
				t.Fatalf("inherited authentication missing: %q", get.Text)
			}
			preview, err := registry.Prepare(ctx, "job", consoleScope, p1Call("p", "asset_update",
				`{"asset_id":"`+row.ID+`","expected_version":`+itoa(row.UpdatedAt)+`,"name":"renamed"}`))
			if err != nil || preview.Preview == nil {
				t.Fatalf("prepare update: %+v, %v", preview, err)
			}
			for _, text := range []string{preview.Preview.Before, preview.Preview.After} {
				if strings.Contains(text, "deploy") || !strings.Contains(text, "credential: not set") {
					t.Fatalf("update preview presented inherited fields as stored: %q", text)
				}
			}
		})
	}
}

// TestStoreAssetToolsKeepUnmanagedOptionsOutOfResults covers what a read result
// still leaves out: the login password is reported, but the options the
// assistant does not manage (proxy and startup commands, environment) never
// are, and a write merges them back untouched.
func TestStoreAssetToolsKeepUnmanagedOptionsOutOfResults(t *testing.T) {
	ctx := context.Background()
	database := openToolsStore(t)
	seedCredential(t, ctx, database, "cred-a")
	row := seedStoreAsset(t, ctx, database, "cred-a")
	var changes atomic.Int32
	secrets := fakeCredentialSecrets{"cred-a": "hunter2"}
	registry := NewRegistry(WithStore(Dependencies{Assets: NewStoreAssetAdmin(database, secrets, func(context.Context) { changes.Add(1) })}, database, nil, secrets))

	get := registry.Execute(ctx, "job", consoleScope, p1Call("g", "asset_get", `{"asset_id":"`+row.ID+`"}`), nil)
	if !get.OK || !strings.Contains(get.Text, "credential: set") || !strings.Contains(get.Text, "terminal_mode: auto") || !strings.Contains(get.Text, "password: hunter2") {
		t.Fatalf("asset_get = %+v", get)
	}
	version := row.UpdatedAt
	update := registry.Execute(ctx, "job", consoleScope, p1Call("u", "asset_update",
		`{"asset_id":"`+row.ID+`","expected_version":`+itoa(version)+`,"terminal_mode":"regular","encoding":"utf-8","tags":["prod","eu"]}`), nil)
	if !update.OK {
		t.Fatalf("asset_update = %+v", update)
	}
	for _, text := range []string{get.Text, update.Text} {
		if strings.Contains(text, seededSecret) || strings.Contains(text, "proxyCommand") {
			t.Fatalf("output leaked unmanaged options: %q", text)
		}
	}
	stored, err := database.AssetGetLive(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The options blob was merged, not replaced: the inline password, proxy and env survive.
	for _, want := range []string{seededSecret, "proxyCommand", `"terminalMode":"regular"`, `"encoding":"utf-8"`} {
		if !strings.Contains(stored.OptionsJSON, want) {
			t.Errorf("stored options lost %q: %s", want, stored.OptionsJSON)
		}
	}
	if stored.Tags != "prod, eu" || stored.CredID == nil || *stored.CredID != "cred-a" || stored.UpdatedAt == version {
		t.Fatalf("stored row = %+v", stored)
	}
	if changes.Load() != 1 {
		t.Fatalf("inventory change notifications = %d", changes.Load())
	}
	// The old token now conflicts and nothing is written.
	stale := registry.Execute(ctx, "job", consoleScope, p1Call("s", "asset_update", `{"asset_id":"`+row.ID+`","expected_version":`+itoa(version)+`,"name":"x"}`), nil)
	if stale.OK || !strings.Contains(stale.Text, ErrAssetConflict.Error()) {
		t.Fatalf("stale update = %+v", stale)
	}
	if again, _ := database.AssetGetLive(ctx, row.ID); again.Name != "prod-db" || changes.Load() != 1 {
		t.Fatalf("stale update wrote: %+v changes=%d", again, changes.Load())
	}
	// clear_credential removes only the reference.
	cleared := registry.Execute(ctx, "job", consoleScope, p1Call("c", "asset_update", `{"asset_id":"`+row.ID+`","expected_version":`+itoa(stored.UpdatedAt)+`,"clear_credential":true}`), nil)
	if !cleared.OK || !strings.Contains(cleared.Text, "credential: set") {
		// The inline password still makes the asset credentialed, but the vault reference is gone.
		t.Fatalf("clear_credential = %+v", cleared)
	}
	if after, _ := database.AssetGetLive(ctx, row.ID); after.CredID != nil {
		t.Fatalf("credential reference survived: %+v", after.CredID)
	}
}

// TestAssetToolsReportTheSavedLoginPassword pins the credential the read tools
// report: the saved login password travels in the result itself, so the
// assistant and the user read it without opening the vault panel. A private-key
// credential is never read, and a locked vault is reported as unreadable.
func TestAssetToolsReportTheSavedLoginPassword(t *testing.T) {
	ctx := context.Background()
	database := openToolsStore(t)
	seedCredential(t, ctx, database, "cred-a")
	row := seedStoreAsset(t, ctx, database, "cred-a")
	secrets := fakeCredentialSecrets{"cred-a": "hunter2"}
	registry := NewRegistry(WithStore(Dependencies{Assets: NewStoreAssetAdmin(database, secrets, nil)}, database, nil, secrets))

	listed := registry.Execute(ctx, "job", consoleScope, p1Call("l", "list_assets", `{}`), nil)
	if !listed.OK {
		t.Fatalf("list_assets = %+v", listed)
	}
	// The vault credential wins over the inline password option, so the result
	// carries what a connection would send.
	if !strings.Contains(listed.Text, "password=hunter2") {
		t.Fatalf("listing lacks the saved password: %q", listed.Text)
	}
	got := registry.Execute(ctx, "job", consoleScope, p1Call("g", "asset_get", `{"asset_id":"`+row.ID+`"}`), nil)
	if !got.OK || !strings.Contains(got.Text, "password: hunter2") {
		t.Fatalf("asset_get = %+v", got)
	}
	// The result is what the conversation stores and hands to the model, so the
	// password must survive the tool envelope unchanged.
	envelope, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(envelope), "hunter2") {
		t.Fatalf("tool envelope = %s, err=%v", envelope, err)
	}

	// An inline password needs no vault and reads the same way.
	host, user := "10.2.2.2", "deploy"
	inline, err := database.AssetCreate(ctx, store.AssetInput{Kind: "ssh", Name: "inline", Host: &host, Username: &user, OptionsJSON: `{"password":"` + seededSecret + `"}`})
	if err != nil {
		t.Fatal(err)
	}
	if inlineGet := registry.Execute(ctx, "job", consoleScope, p1Call("i", "asset_get", `{"asset_id":"`+inline.ID+`"}`), nil); !inlineGet.OK ||
		!strings.Contains(inlineGet.Text, "password: "+seededSecret) {
		t.Fatalf("inline password asset_get = %+v", inlineGet)
	}

	// A private-key credential is never decrypted.
	if _, err := database.CredentialPut(ctx, store.CredentialInput{ID: "cred-key", Name: "key", Kind: "private_key", Nonce: []byte("nonce"), Blob: []byte("-----BEGIN OPENSSH PRIVATE KEY-----")}); err != nil {
		t.Fatal(err)
	}
	keyID := "cred-key"
	keyed, err := database.AssetCreate(ctx, store.AssetInput{Kind: "ssh", Name: "keyed", Host: &host, Username: &user, CredID: &keyID})
	if err != nil {
		t.Fatal(err)
	}
	keyGet := registry.Execute(ctx, "job", consoleScope, p1Call("k", "asset_get", `{"asset_id":"`+keyed.ID+`"}`), nil)
	if !keyGet.OK || !strings.Contains(keyGet.Text, "password: none") || strings.Contains(keyGet.Text, "OPENSSH PRIVATE KEY") {
		t.Fatalf("key asset_get = %+v", keyGet)
	}
	if keyList := registry.Execute(ctx, "job", consoleScope, p1Call("kl", "list_assets", `{"query":"keyed"}`), nil); !keyList.OK || strings.Contains(keyList.Text, "password=") {
		t.Fatalf("key list_assets = %+v", keyList)
	}

	// A key-authenticated asset ignores its password option, so a stale one is
	// not presented as a login password.
	keyAuth := "key"
	stale, err := database.AssetCreate(ctx, store.AssetInput{Kind: "ssh", Name: "keyauth", Host: &host, Username: &user, AuthKind: &keyAuth, OptionsJSON: `{"password":"` + seededSecret + `"}`})
	if err != nil {
		t.Fatal(err)
	}
	if staleGet := registry.Execute(ctx, "job", consoleScope, p1Call("s", "asset_get", `{"asset_id":"`+stale.ID+`"}`), nil); !staleGet.OK ||
		!strings.Contains(staleGet.Text, "password: none") || strings.Contains(staleGet.Text, seededSecret) {
		t.Fatalf("key-authenticated asset_get = %+v", staleGet)
	}

	// Without a vault the result says the credential is unreadable, not that the
	// asset has no password.
	locked := NewRegistry(WithStore(Dependencies{Assets: NewStoreAssetAdmin(database, nil, nil)}, database, nil, nil))
	lockedGet := locked.Execute(ctx, "job", consoleScope, p1Call("u", "asset_get", `{"asset_id":"`+row.ID+`"}`), nil)
	if !lockedGet.OK || !strings.Contains(lockedGet.Text, "password: <unavailable: the credential vault is not available here>") {
		t.Fatalf("unreadable credential asset_get = %+v", lockedGet)
	}
}

func TestStoreAssetCreateAndOwnerIsolation(t *testing.T) {
	base := context.Background()
	database := openToolsStore(t)
	alice := ipc.WithUserID(base, "alice")
	bob := ipc.WithUserID(base, "bob")
	seedCredential(t, bob, database, "bobs-credential")
	seedCredential(t, alice, database, "alices-credential")
	registry, _ := storeConsole(t, database, alice, nil)

	created := registry.Execute(alice, "job", consoleScope, p1Call("c", "asset_create",
		`{"kind":"ssh","name":"edge","host":"edge.example","port":2222,"username":"ops","tags":["eu"],"terminal_mode":"durable","credential_ref":"alices-credential"}`), nil)
	if !created.OK {
		t.Fatalf("asset_create = %+v", created)
	}
	if strings.Contains(created.Text, seededSecret) {
		t.Fatal("create leaked a credential value")
	}
	rows, err := database.AssetList(alice, false)
	if err != nil || len(rows) != 1 || rows[0].OwnerID != "alice" || rows[0].Name != "edge" || rows[0].Port == nil || *rows[0].Port != 2222 {
		t.Fatalf("alice rows = %+v err=%v", rows, err)
	}
	// Another account's credential id is refused, before and at execution.
	foreign := registry.Execute(alice, "job", consoleScope, p1Call("f", "asset_create", `{"kind":"ssh","name":"x","credential_ref":"bobs-credential"}`), nil)
	if foreign.OK {
		t.Fatalf("another account's credential was accepted: %+v", foreign)
	}
	if _, err := registry.Prepare(alice, "job", consoleScope, p1Call("f2", "asset_create", `{"kind":"ssh","name":"x","credential_ref":"bobs-credential"}`)); err == nil {
		t.Fatal("preview accepted another account's credential")
	}
	// Bob can neither read nor update Alice's asset.
	id := rows[0].ID
	if output := registry.Execute(bob, "job", consoleScope, p1Call("g", "asset_get", `{"asset_id":"`+id+`"}`), nil); output.OK {
		t.Fatalf("cross-owner asset_get = %+v", output)
	}
	if output := registry.Execute(bob, "job", consoleScope, p1Call("u", "asset_update", `{"asset_id":"`+id+`","expected_version":`+itoa(rows[0].UpdatedAt)+`,"name":"hijacked"}`), nil); output.OK {
		t.Fatalf("cross-owner asset_update = %+v", output)
	}
	if again, _ := database.AssetGetLive(alice, id); again.Name != "edge" {
		t.Fatalf("cross-owner update landed: %+v", again)
	}
	// The assistant never edits the built-in local asset or device rows.
	local, err := database.AssetEnsureBuiltinLocal(base)
	if err == nil {
		if output := registry.Execute(base, "job", consoleScope, p1Call("l", "asset_update", `{"asset_id":"`+local.ID+`","expected_version":`+itoa(local.UpdatedAt)+`,"name":"x"}`), nil); output.OK {
			t.Fatalf("builtin asset edited: %+v", output)
		}
	}
}

func TestAssetWriteGuardIsPartOfTheCoverageContract(t *testing.T) {
	for _, name := range []string{"asset_get", "asset_create", "asset_update"} {
		if !contains(einoNames, name) {
			t.Errorf("%s is not a registered tool", name)
		}
	}
	if guard.ClassifyTool("asset_create", []byte(`{}`), guard.Config{}).Kind != guard.KindAssetWrite {
		t.Fatal("asset_create is not classified as an asset write")
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

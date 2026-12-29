package production

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/Hello-CTF/NexTerm/internal/ipc"
	"github.com/Hello-CTF/NexTerm/internal/store"
	"github.com/Hello-CTF/NexTerm/internal/vault"
)

func TestVaultCredentialAccounts(t *testing.T) {
	ctx := t.Context()
	database, err := store.OpenInMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	credentialVault := vault.Load(ctx, database)
	if err := credentialVault.InitMaster(ctx, "test-protection"); err != nil {
		t.Fatal(err)
	}
	dispatcher := ipc.NewDispatcher()
	if err := registerVaultCommands(dispatcher, credentialVault, database, nil, false); err != nil {
		t.Fatal(err)
	}
	alice, bob := ipc.WithUserID(ctx, "alice"), ipc.WithUserID(ctx, "bob")
	save := func(kind string) string {
		t.Helper()
		id, err := putProductionCredential(alice, credentialVault, database, "", kind, kind, "fixture-secret")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	password, apiKey := save("password"), save("api_key")
	group, err := database.GroupCreate(alice, store.GroupInput{
		Name: "servers", Defaults: &store.GroupDefaults{Username: "deploy", AuthKind: "password", CredID: password},
	})
	if err != nil {
		t.Fatal(err)
	}
	create := func(owner context.Context, input store.AssetInput) string {
		t.Helper()
		row, err := database.AssetCreate(owner, input)
		if err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	host, port, username, key := "edge.example", int32(2222), "operator", "key"
	direct := create(alice, store.AssetInput{
		Name: "edge", Kind: "ssh", Host: &host, Port: &port, Username: &username, CredID: &password,
		OptionsJSON: `{"env":{"TOKEN":"private-option"}}`, Note: "private-note",
	})
	inherited := create(alice, store.AssetInput{Name: "managed", Kind: "ssh", GroupID: &group.ID})
	defaultUser := create(alice, store.AssetInput{Name: "windows", Kind: "winrm", CredID: &password})
	optionUser := create(alice, store.AssetInput{Name: "container", Kind: "docker", CredID: &password, OptionsJSON: `{"username":"builder"}`})
	create(alice, store.AssetInput{Name: "key passphrase", Kind: "ssh", AuthKind: &key, CredID: &password})
	for _, kind := range []string{"rdp", "vnc"} {
		create(alice, store.AssetInput{Name: kind + " prompt", Kind: kind, CredID: &password, OptionsJSON: `{"promptPassword":true}`})
	}
	create(alice, store.AssetInput{Name: "other type", Kind: "mysql", CredID: &apiKey})
	create(bob, store.AssetInput{Name: "foreign", Kind: "mysql", CredID: &password})
	deleted := create(alice, store.AssetInput{Name: "deleted", Kind: "mysql", CredID: &password})
	if err := database.AssetDelete(alice, deleted); err != nil {
		t.Fatal(err)
	}

	list := func() map[string]credentialDTO {
		t.Helper()
		response := dispatcher.Dispatch(alice, ipc.Request{Command: "vault_list_credentials"}, ipc.Environment{})
		var result []credentialDTO
		requireStoreTestResponse(t, response, &result)
		for _, excluded := range []string{"fixture-secret", "private-option", "private-note", "foreign", "deleted"} {
			if bytes.Contains(response.Data, []byte(excluded)) {
				t.Errorf("unexpected %q in credential listing", excluded)
			}
		}
		byID := make(map[string]credentialDTO)
		for _, item := range result {
			byID[item.ID] = item
		}
		return byID
	}
	result := list()
	got := make(map[string]credentialAccountDTO)
	for _, account := range result[password].Accounts {
		got[account.ID] = account
	}
	want := map[string]credentialAccountDTO{
		direct:      {ID: direct, Name: "edge", Kind: "ssh", Username: username, Host: host, Port: &port},
		inherited:   {ID: inherited, Name: "managed", Kind: "ssh", Username: "deploy"},
		defaultUser: {ID: defaultUser, Name: "windows", Kind: "winrm", Username: "Administrator"},
		optionUser:  {ID: optionUser, Name: "container", Kind: "docker", Username: "builder"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("password accounts = %+v, want %+v", got, want)
	}
	if len(result[apiKey].Accounts) != 0 {
		t.Error("an API key was listed as a login password")
	}
	if !slices.ContainsFunc(result[password].UsedBy, func(ref store.AssetRef) bool {
		return ref.Kind == "group" && ref.ID == group.ID
	}) {
		t.Error("the direct group reference was lost")
	}
	credentialVault.Lock()
	locked := list()[password]
	if len(locked.Accounts) != 0 || !slices.Equal(locked.UsedBy, result[password].UsedBy) {
		t.Error("locking must hide login accounts and preserve direct references")
	}
}

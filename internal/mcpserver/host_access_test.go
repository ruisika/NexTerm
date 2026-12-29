package mcpserver

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hello-CTF/NexTerm/internal/ids"
)

func TestHostTokenNormalization(t *testing.T) {
	id := ids.New()
	hosts := make([]string, maxTokenHosts+1)
	for i := range hosts {
		hosts[i] = ids.New()
	}
	for _, test := range []struct {
		scope TokenScope
		hosts HostAccess
	}{
		{ScopeFull, HostAccess{}},
		{ScopeOperate, HostAccess{AssetIDs: []string{id, " "}}},
		{ScopeFull, HostAccess{AssetIDs: []string{"device/" + id}}},
		{ScopeOperate, HostAccess{AssetIDs: hosts}},
		{ScopeReadOnly, HostAccess{AssetIDs: []string{id}, Exec: true, AutoConnect: true}},
		{ScopeOperate, HostAccess{AssetIDs: []string{id}, AutoConnect: true}},
	} {
		if _, err := (TokenSpec{Name: "invalid", Scope: test.scope, Hosts: &test.hosts}).Normalize(time.Time{}); err == nil {
			t.Errorf("accepted invalid %s policy %+v", test.scope, test.hosts)
		}
	}
	access := &HostAccess{AssetIDs: append(slices.Clone(hosts[:maxTokenHosts]), " "+hosts[0]+" "), Exec: true}
	spec, err := (TokenSpec{Name: "read", Scope: ScopeReadOnly, Hosts: access}).Normalize(time.Time{})
	if err != nil || spec.Hosts == nil || !slices.Equal(spec.Hosts.AssetIDs, hosts[:maxTokenHosts]) {
		t.Fatalf("normalized policy = %+v, %v", spec.Hosts, err)
	}
}

func checkHostTokenLifecycle(t *testing.T, owner string, open func() TokenStore) (string, string) {
	t.Helper()
	ctx := t.Context()
	store := open()
	id := ids.New()
	access := &HostAccess{AssetIDs: []string{id}, Exec: true, AutoConnect: true}
	old, info, err := store.Create(ctx, owner, TokenSpec{Name: "codex", Scope: ScopeOperate, Hosts: access})
	if err != nil {
		t.Fatal(err)
	}
	check := func(h *HostAccess) {
		t.Helper()
		if h == nil || !slices.Equal(h.AssetIDs, []string{id}) || !h.Exec || !h.AutoConnect {
			t.Fatalf("unexpected host access %+v", h)
		}
		// Mutations to an API response must never affect stored permissions.
		h.AssetIDs[0] = ids.New()
		h.Exec = false
	}
	check(access)
	check(info.Hosts)
	listed, err := store.List(ctx, owner)
	if err != nil || len(listed) != 1 {
		t.Fatalf("list = %+v, %v", listed, err)
	}
	check(listed[0].Hosts)
	fresh, rotated, err := store.Rotate(ctx, owner, info.ID, RotationGrace)
	if err != nil {
		t.Fatal(err)
	}
	check(rotated.Hosts)
	for _, tokens := range []TokenStore{store, open()} {
		for _, secret := range []string{old, fresh} {
			if !strings.HasPrefix(secret, hostTokenPrefix) {
				t.Fatal("a host token could be mistaken for a general token")
			}
			token, _, err := tokens.Verify(ctx, secret)
			if err != nil || token.ID != info.ID || token.OwnerID != owner {
				t.Fatalf("verify = %v, %v", token.ID, err)
			}
			check(token.Hosts)
		}
	}
	return fresh, info.ID
}

func checkDamagedHostToken(t *testing.T, store TokenStore, owner, secret, id string) {
	t.Helper()
	listed, err := store.List(t.Context(), owner)
	if err != nil || len(listed) != 1 || listed[0].Hosts == nil || listed[0].Hosts.AssetIDs == nil || len(listed[0].Hosts.AssetIDs) != 0 {
		t.Fatalf("damaged token should have an empty host list: %+v, %v", listed, err)
	}
	if _, _, err := store.Verify(t.Context(), secret); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify damaged host token = %v", err)
	}
	if _, _, err := store.Rotate(t.Context(), owner, id, RotationGrace); !errors.Is(err, errInvalidHostPolicy) {
		t.Fatalf("rotate damaged host token = %v", err)
	}
}

func TestHostTokenDesktopLifecycle(t *testing.T) {
	settings := newMemorySettings()
	open := func() TokenStore { return NewTokens(settings, nil) }
	secret, id := checkHostTokenLifecycle(t, "", open)
	var rows []Token
	if err := json.Unmarshal([]byte(settings.values[TokensSettingKey]), &rows); err != nil {
		t.Fatal(err)
	}
	put := func() {
		t.Helper()
		data, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		settings.values[TokensSettingKey] = string(data)
	}
	unrestricted, hash, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	rows[0].PreviousHash = hash
	put()
	if _, _, err := open().Verify(t.Context(), unrestricted); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verified a mismatched secret prefix: %v", err)
	}
	rows[0].Hosts = nil
	put()
	checkDamagedHostToken(t, open(), "", secret, id)
}

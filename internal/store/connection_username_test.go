package store

import "testing"

func TestResolvedConnectionUsername(t *testing.T) {
	name, empty := "operator", ""
	for _, tc := range []struct {
		kind     string
		username *string
		options  string
		want     string
	}{
		{"ssh", &name, `{"username":"other"}`, name},
		{"ssh", &empty, `{"username":"other"}`, "root"},
		{"ssh", nil, `{"username":"ops"}`, "ops"},
		{"docker", nil, "", "root"},
		{"docker", nil, `{"username":"ops"}`, "ops"},
		{"winrm", nil, `{}`, "Administrator"},
		{"winrm", nil, `{"username":"admin"}`, "admin"},
		{"rdp", nil, `{"username":"other"}`, ""},
		{"mysql", &name, "", name},
		{"local", nil, "", ""},
	} {
		row := ResolvedAsset{AssetRow: AssetRow{Kind: tc.kind, Username: tc.username, OptionsJSON: tc.options}}
		if got := row.ConnectionUsername(); got != tc.want {
			t.Errorf("%s: username = %q, want %q", tc.kind, got, tc.want)
		}
	}
}

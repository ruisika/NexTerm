package store

import "encoding/json"

// ConnectionUsername mirrors the terminal connector after group resolution.
// A non-nil username column overrides the option even when explicitly empty.
func (r ResolvedAsset) ConnectionUsername() string {
	if r.Username != nil && *r.Username != "" {
		return *r.Username
	}
	var fallback string
	switch r.Kind {
	case assetKindSSH, assetKindDocker:
		fallback = "root"
	case assetKindWinRM:
		fallback = "Administrator"
	default:
		return ""
	}
	if r.Username == nil && r.OptionsJSON != "" {
		var options struct {
			Username string `json:"username"`
		}
		if json.Unmarshal([]byte(r.OptionsJSON), &options) == nil && options.Username != "" {
			return options.Username
		}
	}
	return fallback
}

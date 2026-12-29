package mcpserver

import (
	"slices"
	"strings"

	"github.com/Hello-CTF/NexTerm/internal/ids"
	"github.com/Hello-CTF/NexTerm/internal/msg"
)

// HostAccess limits a token to its selected SSH assets and host tools. Only
// general-purpose tokens have a nil HostAccess.
type HostAccess struct {
	AssetIDs    []string `json:"assetIds"`
	Exec        bool     `json:"exec"`
	AutoConnect bool     `json:"autoConnect"`
}

const maxTokenHosts = 256

var errInvalidHostPolicy = msg.New("This token has invalid host permissions. Revoke it and create a new token.")

func (h *HostAccess) clone() *HostAccess {
	if h == nil {
		return nil
	}
	cloned := *h
	cloned.AssetIDs = slices.Clone(h.AssetIDs)
	return &cloned
}

func (h *HostAccess) normalize(scope TokenScope) (*HostAccess, error) {
	if h == nil {
		return nil, nil
	}
	if h.AutoConnect && (!h.Exec || scope == ScopeReadOnly) {
		return nil, msg.New("Automatic connection requires command execution and a token that is not read-only")
	}
	clean := &HostAccess{Exec: h.Exec, AutoConnect: h.AutoConnect}
	seen := make(map[string]bool)
	for _, raw := range h.AssetIDs {
		id := strings.TrimSpace(raw)
		if !ids.Valid(id) {
			return nil, msg.New("ID has an invalid format")
		}
		if !seen[id] {
			seen[id] = true
			clean.AssetIDs = append(clean.AssetIDs, id)
			if len(clean.AssetIDs) > maxTokenHosts {
				break
			}
		}
	}
	if len(clean.AssetIDs) == 0 || len(clean.AssetIDs) > maxTokenHosts {
		return nil, msg.Errorf("Select between 1 and %d SSH hosts", maxTokenHosts)
	}
	return clean, nil
}

// An older build must reject restricted secrets. Mark their IDs as well so a
// lost host policy cannot turn into a general token when the secret rotates.
const (
	hostTokenPrefix   = "nxh_"
	hostTokenIDPrefix = "host-"
)

func newTokenID(hosts *HostAccess) string {
	if hosts != nil {
		return hostTokenIDPrefix + ids.New()
	}
	return ids.New()
}

func (t Token) validPolicy() bool {
	if strings.HasPrefix(t.ID, hostTokenIDPrefix) != (t.Hosts != nil) {
		return false
	}
	if t.Hosts == nil {
		return true
	}
	scope, ok := ParseScope(string(t.Scope))
	if !ok || scope != t.Scope {
		return false
	}
	clean, err := t.Hosts.normalize(scope)
	return err == nil && slices.Equal(clean.AssetIDs, t.Hosts.AssetIDs)
}

func (t Token) acceptsSecret(secret string) bool {
	return strings.HasPrefix(secret, hostTokenPrefix) == (t.Hosts != nil) && t.validPolicy()
}

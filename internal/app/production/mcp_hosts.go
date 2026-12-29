package production

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Hello-CTF/NexTerm/internal/ai/guard"
	"github.com/Hello-CTF/NexTerm/internal/ai/tools"
	"github.com/Hello-CTF/NexTerm/internal/ipc"
	"github.com/Hello-CTF/NexTerm/internal/mcpserver"
	"github.com/Hello-CTF/NexTerm/internal/msg"
	"github.com/Hello-CTF/NexTerm/internal/session"
	"github.com/Hello-CTF/NexTerm/internal/store"
)

var errMCPHostUnavailable = msg.New("The selected SSH host is unavailable or is not authorized for this token")
var errMCPHostArgs = msg.New("The tool arguments are not a valid JSON object")

type mcpHost struct {
	AssetID string `json:"asset_id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int32  `json:"port"`
}

func (h mcpHost) label() string {
	return fmt.Sprintf("SSH %q (%s) [%s]", h.Name, net.JoinHostPort(h.Host, strconv.Itoa(int(h.Port))), h.AssetID)
}

func mcpSSHHost(ctx context.Context, row store.AssetRow) (mcpHost, bool) {
	if row.Kind != session.KindSSH || row.OwnerID != ipc.OwnerID(ctx) || row.Host == nil || strings.TrimSpace(*row.Host) == "" {
		return mcpHost{}, false
	}
	host := mcpHost{AssetID: row.ID, Name: row.Name, Host: *row.Host, Port: 22}
	if row.Port != nil {
		host.Port = *row.Port
	}
	return host, true
}

// Project only owner-visible SSH endpoints. Never send options, credentials, notes or other assets to the client.
func (r *mcpRuntime) mcpHosts(ctx context.Context, access *mcpserver.HostAccess, query string) ([]mcpHost, error) {
	rows, err := r.services.Store.AssetListKind(ctx, session.KindSSH)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(access.AssetIDs))
	for _, id := range access.AssetIDs {
		allowed[id] = true
	}
	query = strings.ToLower(strings.TrimSpace(query))
	hosts := make([]mcpHost, 0, len(allowed))
	for _, row := range rows {
		if !allowed[row.ID] || !strings.Contains(strings.ToLower(row.Name), query) {
			continue
		}
		if host, ok := mcpSSHHost(ctx, row); ok {
			hosts = append(hosts, host)
		}
	}
	return hosts, nil
}

// The MCP SDK forwards raw arguments. Accept exactly the advertised keys and types, even from clients that
// skip schema validation. In particular, no session, tags or batch selectors may reach exec_commands.
func mcpHostArgs(raw json.RawMessage, fields map[string]any) error {
	if len(raw) == 0 {
		return nil
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(raw, &args) != nil || args == nil {
		return errMCPHostArgs
	}
	for key, value := range args {
		dest, ok := fields[key]
		if !ok || string(value) == "null" || json.Unmarshal(value, dest) != nil {
			return errMCPHostArgs
		}
	}
	return nil
}

func (r *mcpRuntime) listMCPHosts(ctx context.Context, access *mcpserver.HostAccess, args json.RawMessage) tools.Output {
	var query string
	if err := mcpHostArgs(args, map[string]any{"query": &query}); err != nil {
		return tools.Fail(err)
	}
	hosts, err := r.mcpHosts(ctx, access, query)
	if err != nil {
		return tools.Fail(err)
	}
	text, err := mcpserver.EncodeJSON(map[string]any{"hosts": hosts})
	if err != nil {
		return tools.Fail(err)
	}
	return tools.OK(text)
}

func (r *mcpRuntime) mcpHostCommand(ctx context.Context, caller mcpserver.Caller, raw json.RawMessage) (tools.Scope, json.RawMessage, error) {
	var id, command string
	timeout := 60
	if err := mcpHostArgs(raw, map[string]any{"asset_id": &id, "command": &command, "timeout": &timeout}); err != nil {
		return tools.Scope{}, nil, err
	}
	if !slices.Contains(caller.Hosts.AssetIDs, id) {
		return tools.Scope{}, nil, errMCPHostUnavailable
	}
	if strings.TrimSpace(command) == "" {
		return tools.Scope{}, nil, msg.New("The command cannot be empty")
	}
	if timeout < 1 || timeout > 300 {
		return tools.Scope{}, nil, msg.New("timeout must be between 1 and 300 seconds")
	}
	args, err := json.Marshal(tools.ExecCommandsArgs{Commands: []string{command}, Timeout: timeout})
	if err != nil {
		return tools.Scope{}, nil, err
	}
	row, err := r.services.Store.AssetGetLive(ctx, id)
	if err != nil {
		return tools.Scope{}, nil, err
	}
	if _, ok := mcpSSHHost(ctx, row); !ok || row.ID != id {
		return tools.Scope{}, nil, errMCPHostUnavailable
	}
	sid, err := resolveProductionAssetSession(ctx, r.services, id)
	if errors.Is(err, tools.ErrNoLiveSession) && caller.Hosts.AutoConnect {
		sid, err = r.connectMCPHost(ctx, caller, id, args)
	}
	if err != nil {
		return tools.Scope{}, nil, err
	}
	scope := tools.Scope{AssetID: id, SessionID: sid}
	if _, err := r.checkMCPHostSession(ctx, caller.Hosts, scope); err != nil {
		return tools.Scope{}, nil, err
	}
	return scope, args, nil
}

// Reuse the AI terminal's connection gates without opening a PTY. A client cannot establish a new trust
// record: the user must have connected here with the same host, credentials and route.
func (r *mcpRuntime) connectMCPHost(ctx context.Context, caller mcpserver.Caller, id string, args json.RawMessage) (string, error) {
	config, err := r.assetPermission(ctx, caller.Scope, id)
	if err != nil {
		return "", err
	}
	if config.Mode == guard.ReadOnly {
		return "", msg.New("Read-only permission mode forbids this operation")
	}
	if d := guard.Decide(config, guard.ClassifyTool("exec_commands", args, config), nil); d.Action == guard.ActionDeny {
		return "", msg.Errorf("Denied by permission policy: %s", d.Reason)
	}
	ctx, err = productionAITargetContext(ctx, r.services.desktop)
	if err != nil {
		return "", err
	}
	if err := authorizeSurfaceConnect(ctx, r.services, aiTerminalConnectOptInSettingKeyForUser, aiTerminalConnectProductionOptInSettingKeyForUser, caller.OwnerID, id); err != nil {
		return "", err
	}
	row, err := r.services.Store.AssetGetLiveResolved(ctx, id)
	if err != nil {
		return "", err
	}
	if _, ok := mcpSSHHost(ctx, row.AssetRow); !ok || row.ID != id {
		return "", errMCPHostUnavailable
	}
	return dialResolvedAssetStrict(ctx, r.services, caller.OwnerID, row, connectUnattended)
}

// Check the actual session against the current saved destination before execution and again after approval.
func (r *mcpRuntime) checkMCPHostSession(ctx context.Context, access *mcpserver.HostAccess, scope tools.Scope) (mcpHost, error) {
	if !slices.Contains(access.AssetIDs, scope.AssetID) || scope.SessionID == "" {
		return mcpHost{}, errMCPHostUnavailable
	}
	if err := r.validateScope(ctx, scope); err != nil {
		return mcpHost{}, err
	}
	row, err := r.services.Store.AssetGetLiveResolved(ctx, scope.AssetID)
	if err != nil {
		return mcpHost{}, err
	}
	host, ok := mcpSSHHost(ctx, row.AssetRow)
	if !ok || host.AssetID != scope.AssetID {
		return mcpHost{}, errMCPHostUnavailable
	}
	target, err := r.services.Store.ConnectionTargetOf(ctx, row)
	if err != nil {
		return mcpHost{}, err
	}
	connected, err := r.services.Sessions.SessionFor(ctx, scope.SessionID)
	if err != nil {
		return mcpHost{}, err
	}
	asset := connected.Asset()
	if !asset.StoreBacked || asset.ID != scope.AssetID || asset.Kind != session.KindSSH || connected.Info().Status != session.StatusConnected || asset.TargetFingerprint == "" || asset.TargetFingerprint != target.Fingerprint {
		return mcpHost{}, msg.New("The SSH connection no longer matches the saved host. Reconnect it in NexTerm.")
	}
	return host, nil
}

// The production classification and permission mode can change independently of the SSH endpoint.
func (r *mcpRuntime) recheckMCPHostApproval(ctx context.Context, caller mcpserver.Caller, scope tools.Scope, args json.RawMessage, required []string) error {
	if _, err := r.checkMCPHostSession(ctx, caller.Hosts, scope); err != nil {
		return err
	}
	names, err := r.environment(ctx, scope.AssetID)
	if err != nil || !slices.Equal(names, required) {
		return errMCPHostUnavailable
	}
	config, err := r.assetPermission(ctx, caller.Scope, scope.AssetID)
	if err != nil {
		return err
	}
	if guard.Decide(config, guard.ClassifyTool("exec_commands", args, config), nil).Action == guard.ActionDeny {
		return errMCPHostUnavailable
	}
	return nil
}

// A tabless session can otherwise be reclaimed while a caller awaits approval or a command is running.
func (r *mcpRuntime) hostSessionInUse(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hostCalls[id] > 0
}

func (r *mcpRuntime) holdHostSession(id string) func() {
	r.mu.Lock()
	if r.hostCalls == nil {
		r.hostCalls = make(map[string]int)
	}
	r.hostCalls[id]++
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.hostCalls[id]--; r.hostCalls[id] == 0 {
			delete(r.hostCalls, id)
		}
	}
}

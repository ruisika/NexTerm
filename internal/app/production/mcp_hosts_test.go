package production

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hello-CTF/NexTerm/internal/ai/guard"
	"github.com/Hello-CTF/NexTerm/internal/ai/tools"
	"github.com/Hello-CTF/NexTerm/internal/ipc"
	"github.com/Hello-CTF/NexTerm/internal/mcpserver"
	"github.com/Hello-CTF/NexTerm/internal/mcpserver/mcphttp"
	"github.com/Hello-CTF/NexTerm/internal/session"
	"github.com/Hello-CTF/NexTerm/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPServerHostTokenOnlyListsSelectedOwnedSSHAssets(t *testing.T) {
	h := newMCPServerHarness(t, time.Minute)
	h.runtime.services = &ProductionServices{Store: h.database}
	cookie, csrf := h.login(t, h.alice)
	owner := ipc.WithUserID(t.Context(), h.alice.ID)
	alice, err := h.database.AssetListKind(owner, session.KindSSH)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := h.database.AssetListKind(ipc.WithUserID(t.Context(), h.bob.ID), session.KindSSH)
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.database.AssetCreate(owner, store.AssetInput{Name: "other", Kind: session.KindSSH, Host: new("host.invalid")})
	if err != nil {
		t.Fatal(err)
	}
	nonSSH, err := h.database.AssetCreate(owner, store.AssetInput{Name: "telnet", Kind: session.KindTelnet, Host: new("host.invalid")})
	if err != nil {
		t.Fatal(err)
	}
	create := func(scope string, hosts *mcpserver.HostAccess) ipc.Response {
		return h.rpc(t, cookie, csrf, "mcp_token_create", mcpTokenCreateRequest{Name: "codex", Scope: scope, Hosts: hosts})
	}
	for _, id := range []string{bob[0].ID, nonSSH.ID} {
		if create("hosts:operate", &mcpserver.HostAccess{AssetIDs: []string{alice[0].ID, id}}).OK {
			t.Fatal("foreign or non-SSH host granted")
		}
	}
	access := &mcpserver.HostAccess{AssetIDs: []string{alice[0].ID}}
	if create("hosts:operate", nil).OK || create("operate", access).OK {
		t.Fatal("accepted an incomplete host restriction")
	}
	result := create("hosts:operate", access)
	if !result.OK {
		t.Fatalf("create: %+v", result.Error)
	}
	var issued mcpTokenSecretDTO
	if err := json.Unmarshal(mustJSON(t, result.Data), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.Token.Hosts == nil || !slices.Equal(issued.Token.Hosts.AssetIDs, access.AssetIDs) || !issued.State.SupportsHostAccess {
		t.Fatal("missing host policy")
	}
	client := h.mustConnect(t, issued.Secret)
	list := func(query string) []mcpHost {
		t.Helper()
		text, failed, err := callText(t, client, "list_hosts", map[string]any{"query": query})
		var out struct {
			Hosts []mcpHost `json:"hosts"`
		}
		if err != nil || failed || json.Unmarshal([]byte(text), &out) != nil || out.Hosts == nil || strings.Contains(text, other.ID) || strings.Contains(text, bob[0].ID) {
			t.Fatalf("list_hosts: %s %v", text, err)
		}
		return out.Hosts
	}
	if hosts := list(""); len(hosts) != 1 || hosts[0].AssetID != alice[0].ID || len(list(" ALICE ")) != 1 || len(list("other")) != 0 {
		t.Fatalf("unexpected host list: %+v", hosts)
	}
	if err := h.database.AssetDelete(owner, alice[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(list("")) != 0 {
		t.Fatal("deleted host still visible")
	}
	if !h.rpc(t, cookie, csrf, "mcp_token_revoke", mcpTokenRequest{ID: issued.Token.ID}).OK {
		t.Fatal("cannot revoke host token")
	}
	if _, err := h.connect(t, issued.Secret); err == nil {
		t.Fatal("revoked host token accepted")
	}
}

func newHostMCPRuntime(t *testing.T) (*mcpRuntime, *execBatchSSHFixture, sessionInfoDTO) {
	t.Helper()
	fixture := newExecBatchSSHFixture(t)
	production, connected := newExecBatchSSHProduction(t, fixture, 1)
	services := &production.Services
	services.mcpEndpoint = mcphttp.New
	r := newMCPRuntime(services)
	if r == nil {
		t.Fatal("desktop MCP unavailable")
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	if err := r.guard.Set(t.Context(), guard.Config{Mode: guard.ReadWrite}); err != nil {
		t.Fatal(err)
	}
	return r, fixture, connected[0]
}

// Exercise the desktop token IPC, authenticated MCP transport and a real loopback SSH server together.
func TestMCPHostCommandOverSSH(t *testing.T) {
	r, fixture, connected := newHostMCPRuntime(t)
	ctx := t.Context()
	id := *connected.AssetID
	dispatcher := ipc.NewDispatcher()
	if err := registerMCPCommands(dispatcher, r); err != nil {
		t.Fatal(err)
	}
	access := &mcpserver.HostAccess{AssetIDs: []string{id}, Exec: true, AutoConnect: true}
	created := dispatchExecBatchTest(dispatcher, ctx, "mcp_token_create", mcpTokenCreateRequest{Name: "codex", Scope: "hosts:operate", Hosts: access})
	issued := decodeExecBatchTest[mcpTokenSecretDTO](t, created)
	status := r.server.Apply(ctx, mcpserver.ServerConfig{Enabled: true, Address: mcpserver.AddressLoopback})
	if !status.Running {
		t.Fatalf("listener: %+v", status)
	}
	agent := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	client, err := agent.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: status.URL, MaxRetries: -1, HTTPClient: &http.Client{Transport: mcpBearer(issued.Secret)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	run := func(wantOK bool, input map[string]any) {
		t.Helper()
		text, failed, err := callText(t, client, "exec_command", input)
		if err != nil || failed == wantOK {
			t.Fatalf("exec_command(%v): %q, failed=%v, err=%v", input, text, failed, err)
		}
		if wantOK {
			var out tools.Output
			if json.Unmarshal([]byte(text), &out) != nil || !out.OK || out.ExitCode != 0 || !strings.Contains(out.Text, "pwd") {
				t.Fatalf("missing command result: %q", text)
			}
			select {
			case cmd := <-fixture.requests:
				if cmd != "pwd" {
					t.Fatalf("SSH received %q", cmd)
				}
			case <-time.After(time.Second):
				t.Fatal("SSH did not receive the command")
			}
		}
	}
	for key, value := range map[string]any{"session_id": connected.ID, "asset_ids": []string{id}, "tags": []string{"dev"}, "timeout": 0, "commands": []string{"pwd"}, "command": " ", "asset_id": "unknown"} {
		input := map[string]any{"asset_id": id, "command": "pwd"}
		input[key] = value
		run(false, input)
	}
	if fixture.execCount.Load() != 0 {
		t.Fatal("invalid input reached SSH")
	}
	input := map[string]any{"asset_id": id, "command": "pwd", "timeout": 10}
	run(true, input)
	if err := r.services.Sessions.Disconnect(connected.ID); err != nil {
		t.Fatal(err)
	}
	run(false, input)
	enableAiTerminalConnectOptIn(t, ctx, r.services.Store)
	run(true, input)
	if tabs := r.services.Sessions.ListTabs(); len(tabs) != 0 {
		t.Fatalf("created terminals: %+v", tabs)
	}
	if fixture.execCount.Load() != 2 {
		t.Fatalf("unexpected SSH executions: %d", fixture.execCount.Load())
	}
}

func TestMCPHostCommandChecksApprovalTarget(t *testing.T) {
	r, fixture, connected := newHostMCPRuntime(t)
	id := *connected.AssetID
	access := &mcpserver.HostAccess{AssetIDs: []string{id}, Exec: true}
	_, token, err := r.tokens.Create(t.Context(), "", mcpserver.TokenSpec{Name: "test", Hosts: access})
	if err != nil {
		t.Fatal(err)
	}
	caller := mcpserver.Caller{TokenID: token.ID, TokenName: token.Name, Scope: token.Scope, Hosts: token.Hosts, SessionID: "host-test"}
	pending := make(chan mcpserver.Approval, 1)
	r.approvals = mcpserver.NewApprovals(time.Minute, nil, func(_ string, requests []mcpserver.Approval) {
		if len(requests) > 0 {
			pending <- requests[0]
		}
	})
	h := &mcpTestRuntime{runtime: r}
	args := fmt.Sprintf(`{"asset_id":%q,"command":"normal-exit"}`, id)
	for _, tool := range []string{"list_assets", "exec_commands", "terminal_create", "database_connections"} {
		if result, err := r.Call(t.Context(), caller, tool, nil); err != nil || !result.IsError {
			t.Fatalf("unexpected tool allowed: %s", tool)
		}
	}
	listOnly := caller
	listOnly.Hosts = &mcpserver.HostAccess{AssetIDs: []string{id}}
	if result, err := r.Call(t.Context(), listOnly, "exec_command", json.RawMessage(args)); err != nil || !result.IsError {
		t.Fatalf("list-only token accepted: %+v, %v", result, err)
	}
	read := caller
	read.Scope = mcpserver.ScopeReadOnly
	if result, err := r.Call(t.Context(), read, "exec_command", json.RawMessage(args)); err != nil || !result.IsError {
		t.Fatalf("read-only accepted: %+v, %v", result, err)
	}
	for _, action := range []string{"deny", "allow", "read-only", "retag", "change-target"} {
		done := h.callAsync(caller, "exec_command", args)
		var request mcpserver.Approval
		select {
		case request = <-pending:
		case result := <-done:
			t.Fatalf("no confirmation for %s: %+v", action, result)
		case <-time.After(5 * time.Second):
			t.Fatal("no confirmation")
		}
		if request.Tool != "exec_command" || !strings.Contains(request.Rendered, id) || !slices.Equal(request.Commands, []string{"normal-exit"}) || !r.hostSessionInUse(connected.ID) {
			t.Fatalf("incomplete confirmation: %+v", request)
		}
		switch action {
		case "read-only":
			err = r.guard.Set(t.Context(), guard.Config{Mode: guard.ReadOnly})
		case "retag":
			_, err = r.services.Store.AssetUpdate(t.Context(), id, store.AssetPatch{Tags: new("prod")})
		case "change-target":
			if !slices.Contains(request.RequiredEnvironmentNames, "production") {
				t.Fatalf("missing production challenge: %+v", request)
			}
			_, err = r.services.Store.AssetUpdate(t.Context(), id, store.AssetPatch{Host: store.Optional[string]{Set: true, Value: new("changed.invalid")}})
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := r.approvals.Answer("", request.ID, mcpserver.ApprovalAnswer{Allow: action != "deny", EnvironmentNames: request.RequiredEnvironmentNames}); err != nil {
			t.Fatal(err)
		}
		result := <-done
		if action == "allow" {
			var output tools.Output
			if !result.ok() || json.Unmarshal([]byte(result.Text), &output) != nil || output.ExitCode != 23 {
				t.Fatalf("lost nonzero SSH exit: %+v", result)
			}
		} else if result.ok() {
			t.Fatalf("%s executed: %+v", action, result)
		}
		if action == "read-only" {
			if err := r.guard.Set(t.Context(), guard.Config{Mode: guard.ReadWrite}); err != nil {
				t.Fatal(err)
			}
		}
		if r.hostSessionInUse(connected.ID) {
			t.Fatal("completed command holds the connection")
		}
	}
	if fixture.execCount.Load() != 1 {
		t.Fatalf("unexpected SSH executions: %d", fixture.execCount.Load())
	}
}

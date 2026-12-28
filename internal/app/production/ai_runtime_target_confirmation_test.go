package production

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Hello-CTF/NexTerm/internal/ai/agent"
	"github.com/Hello-CTF/NexTerm/internal/ai/guard"
	"github.com/Hello-CTF/NexTerm/internal/ai/hitl"
	"github.com/Hello-CTF/NexTerm/internal/ai/tools"
	"github.com/Hello-CTF/NexTerm/internal/session"
	"github.com/Hello-CTF/NexTerm/internal/store"
)

func TestConsoleQuestionThenAssetRename(t *testing.T) {
	ctx := t.Context()
	database, err := store.OpenInMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	host := "web.example"
	asset, err := database.AssetCreate(ctx, store.AssetInput{Kind: "ssh", Name: "web", Host: &host, Tags: "env:production"})
	if err != nil {
		t.Fatal(err)
	}
	name := "edge"
	update, err := json.Marshal(tools.AssetUpdateArgs{AssetID: asset.ID, ExpectedVersion: asset.UpdatedAt, Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request spawnScriptRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case len(request.Tools) == 0:
			spawnWriteContent(w, "Rename a host")
		case !spawnHasRole(&request, "tool"):
			spawnWriteToolCall(w, "ask", "ask_user", `{"question":"Which host and new name?"}`)
		case strings.Contains(spawnLastToolText(&request), "web to edge"):
			spawnWriteToolCall(w, "rename", "asset_update", string(update))
		default:
			spawnWriteContent(w, "done")
		}
	}))
	t.Cleanup(provider.Close)
	// The open session belongs to another host. The rename target is offline.
	services, _ := composeRestartRuntime(t, database, provider.URL)
	if err := services.Guard.Set(ctx, guard.Config{Mode: guard.FullAccess}); err != nil {
		t.Fatal(err)
	}
	stream := &agent.SliceStream{}
	run, err := services.Agent.Start(ctx, agent.ChatArgs{Message: "Rename a host", Scope: tools.Scope{Kind: tools.ScopeKindConsole}}, agent.StaticStream(stream))
	if err != nil {
		t.Fatal(err)
	}
	question := waitOutcomeEvent(t, stream, "questionRequired")
	if err := services.Agent.Answer(agent.Answer{JobID: run.JobID, CallID: question.ID, Nonce: question.Nonce, Text: "web to edge"}); err != nil {
		t.Fatal(err)
	}
	confirm := waitOutcomeEvent(t, stream, "confirmRequired")
	if confirm.Tool != "asset_update" || confirm.Preview == nil || !strings.Contains(confirm.Preview.Before, "name: web") || !strings.Contains(confirm.Preview.After, "name: edge") {
		t.Fatalf("rename preview = %+v", confirm.Preview)
	}
	approval := agent.Confirmation{JobID: run.JobID, CallID: confirm.ID, Nonce: confirm.Nonce, Decision: "allow"}
	if err := services.Agent.Confirm(approval); !errors.Is(err, hitl.ErrEnvironmentNamesMismatch) {
		t.Fatalf("approval without the target's production challenge = %v", err)
	}
	if before, err := database.AssetGetLive(ctx, asset.ID); err != nil || before.Name != asset.Name {
		t.Fatalf("asset before approval = %+v err=%v", before, err)
	}
	approval.EnvironmentNames = []string{"production"}
	if err := services.Agent.Confirm(approval); err != nil {
		t.Fatal(err)
	}
	waitOutcomeClosed(t, stream)
	if completed, err := database.RunGet(ctx, run.JobID); err != nil || completed.Status != store.RunStatusCompleted || completed.Answer != "done" {
		t.Fatalf("rename run = %+v err=%v", completed, err)
	}
	after, err := database.AssetGetLive(ctx, asset.ID)
	if err != nil || after.Name != name || after.Host == nil || *after.Host != host {
		t.Fatalf("asset after approval = %+v err=%v", after, err)
	}
}

const crossAssetProductionCommand = "touch /tmp/nexterm-cross-asset-confirmation"

type crossAssetConfirmationScript struct {
	assetID  string
	sendKeys bool
}

func (s *crossAssetConfirmationScript) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		http.Error(writer, err.Error(), http.StatusBadRequest)
		return
	}
	var parsed spawnScriptRequest
	if err := json.Unmarshal(body, &parsed); err != nil {
		http.Error(writer, err.Error(), http.StatusBadRequest)
		return
	}
	writer.Header().Set("Content-Type", "text/event-stream")
	var results []tools.Output
	for _, message := range parsed.Messages {
		if message.Role == "tool" {
			var result tools.Output
			if err := json.Unmarshal([]byte(spawnMessageText(message.Content)), &result); err != nil {
				http.Error(writer, err.Error(), http.StatusBadRequest)
				return
			}
			results = append(results, result)
		}
	}
	if len(results) == 0 {
		input := tools.TerminalCreateArgs{AssetID: s.assetID}
		if !s.sendKeys {
			input.Command = crossAssetProductionCommand
		}
		args, _ := json.Marshal(input)
		spawnWriteToolCall(writer, "create-prod", "terminal_create", string(args))
		return
	}
	if s.sendKeys && len(results) == 1 && results[0].Terminal != nil {
		args, _ := json.Marshal(tools.SendKeysArgs{TabID: results[0].Terminal.Handle, Keys: crossAssetProductionCommand, Enter: true})
		spawnWriteToolCall(writer, "send-prod", "send_keys", string(args))
		return
	}
	spawnWriteContent(writer, "done")
}

func TestProductionCrossAssetConfirmationBindsActualTarget(t *testing.T) {
	for _, sendKeys := range []bool{false, true} {
		name := "startup command"
		if sendKeys {
			name = "send keys to created tab handle"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			database, err := store.OpenInMemory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			staging, err := database.AssetCreate(ctx, store.AssetInput{Kind: "ssh", Name: "staging", Tags: "env:staging"})
			if err != nil {
				t.Fatal(err)
			}
			production, err := database.AssetCreate(ctx, store.AssetInput{Kind: "ssh", Name: "production", Tags: "env:production"})
			if err != nil {
				t.Fatal(err)
			}
			provider := httptest.NewServer(&crossAssetConfirmationScript{assetID: production.ID, sendKeys: sendKeys})
			t.Cleanup(provider.Close)
			services, transport := composeTakeoverRuntime(t, database, provider.URL, staging.ID, false)
			if _, err := services.Sessions.Connect(ctx, session.Asset{ID: production.ID, Kind: session.KindSSH}); err != nil {
				t.Fatal(err)
			}
			tab, err := services.Sessions.TabFor(ctx, "tab-takeover")
			if err != nil {
				t.Fatal(err)
			}
			stream := &agent.SliceStream{}
			response, err := services.Agent.Start(ctx, agent.ChatArgs{Message: "operate on the target", Scope: tools.Scope{SessionID: tab.SessionID, TabID: tab.ID}}, agent.StaticStream(stream))
			if err != nil {
				t.Fatal(err)
			}
			approve := func(callID string) {
				t.Helper()
				var confirmation agent.Event
				deadline := time.Now().Add(5 * time.Second)
				for confirmation.ID == "" {
					events, closed := stream.Snapshot()
					for _, event := range events {
						if event.Type == "confirmRequired" && event.ID == callID {
							confirmation = event
							break
						}
					}
					if confirmation.ID == "" {
						if closed || time.Now().After(deadline) {
							t.Fatalf("missing confirmation %s: %+v", callID, events)
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				snapshot, err := services.Agent.HITLSnapshot(response.JobID)
				if err != nil {
					t.Fatal(err)
				}
				if len(snapshot.Pending) != 1 || snapshot.Pending[0].AssetID != production.ID {
					t.Fatalf("pending target = %+v, want production asset %s", snapshot.Pending, production.ID)
				}
				if len(confirmation.RequiredEnvironmentNames) != 1 || confirmation.RequiredEnvironmentNames[0] != "production" {
					t.Fatalf("production challenge = %v", confirmation.RequiredEnvironmentNames)
				}
				answer := agent.Confirmation{JobID: response.JobID, CallID: callID, Nonce: confirmation.Nonce, Decision: "allow"}
				if err := services.Agent.Confirm(answer); !errors.Is(err, hitl.ErrEnvironmentNamesMismatch) {
					t.Fatalf("bare cross-asset approval = %v", err)
				}
				if strings.Contains(string(transport.written()), crossAssetProductionCommand) {
					t.Fatal("production command reached the terminal before the challenge was answered")
				}
				answer.EnvironmentNames = []string{"production"}
				if err := services.Agent.Confirm(answer); err != nil {
					t.Fatal(err)
				}
			}
			approve("create-prod")
			if sendKeys {
				approve("send-prod")
			}
			waitOutcomeClosed(t, stream)
			if !strings.Contains(string(transport.written()), crossAssetProductionCommand) {
				t.Fatal("approved production command did not reach the actual terminal")
			}
		})
	}
}

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Hello-CTF/NexTerm/internal/ai/provider"
	"github.com/Hello-CTF/NexTerm/internal/ai/tools"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestPiRetryNeverReplaysTool(t *testing.T) {
	for _, test := range []struct {
		name        string
		rejectAgain bool
	}{{"recovered", false}, {"still too large", true}} {
		t.Run(test.name, func(t *testing.T) {
			var actions, attempts atomic.Int32
			chat := &compactionModel{generate: func(ctx context.Context, input []*schema.Message) (*schema.Message, error) {
				return schema.AssistantMessage("Inventory checked", nil), nil
			}}
			overflow := &provider.HTTPError{StatusCode: 400, Body: "context_length_exceeded"}
			chat.stream = func(ctx context.Context, input []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
				switch attempts.Add(1) {
				case 1:
					return schema.StreamReaderFromArray([]*schema.Message{toolCallMessage(namedToolCall("check", "list_assets", "{}"))}), nil
				case 2:
					// A provider may only reject the prompt on the first Recv.
					reader, writer := schema.Pipe[*schema.Message](1)
					writer.Send(nil, overflow)
					writer.Close()
					return reader, nil
				case 3:
					if !strings.Contains(flattenMessages(input), "Inventory checked") {
						return nil, errors.New("missing recovered context")
					}
					if test.rejectAgain {
						return nil, overflow
					}
					return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("finished", nil)}), nil
				default:
					return nil, errors.New("unexpected extra request")
				}
			}
			runner, _ := testRunner(t, chat, tools.Dependencies{ListAssets: func(context.Context) ([]tools.Asset, error) {
				actions.Add(1)
				return []tools.Asset{{ID: "asset", Name: strings.Repeat("test", 500), Kind: "ssh"}}, nil
			}}, 5)
			stream := &SliceStream{}
			startTestJob(t, runner, stream, "check inventory")
			events := waitClosed(t, stream)
			done, failed := terminalCounts(events)
			if actions.Load() != 1 || attempts.Load() != 3 || done+failed != 1 || (failed == 1) != test.rejectAgain {
				t.Fatalf("actions=%d attempts=%d done=%d failed=%d last=%+v", actions.Load(), attempts.Load(), done, failed, events[len(events)-1])
			}
		})
	}
}

func TestPiRefusesTruncatedToolEvenWhenArgumentsParse(t *testing.T) {
	var executions atomic.Int32
	msg := toolCallMessage(namedToolCall("partial", "list_assets", "{}"))
	msg.ResponseMeta = &schema.ResponseMeta{FinishReason: "length"}
	runner, _ := testRunner(t, sequenceModel(msg, schema.AssistantMessage("done", nil)), tools.Dependencies{
		ListAssets: func(context.Context) ([]tools.Asset, error) { executions.Add(1); return nil, nil },
	}, 3)
	stream := &SliceStream{}
	startTestJob(t, runner, stream, "check inventory")
	events := waitClosed(t, stream)
	if executions.Load() != 0 {
		t.Fatal("truncated action executed")
	}
	for _, event := range events {
		if event.Type == "toolResult" && event.ID == "partial" && !event.OK && strings.Contains(event.Text, "did not run") && !strings.Contains(event.Text, "not valid JSON") {
			return
		}
	}
	t.Fatalf("missing failed tool result: %+v", events)
}

func TestPiHistoryKeepsRecentToolBatchAcrossRuns(t *testing.T) {
	ctx := t.Context()
	chat := &compactionModel{generate: func(ctx context.Context, input []*schema.Message) (*schema.Message, error) {
		if strings.Contains(flattenMessages(input), "recent-result") {
			return nil, errors.New("recent output was included in summary")
		}
		return schema.AssistantMessage("old progress", nil), nil
	}}
	runner, storage := compactionRunner(t, chat, 8000)
	row, err := storage.ConvCreate(ctx, "history", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		kind    string
		payload map[string]any
	}{
		{"user", map[string]any{"role": "user", "content": strings.Repeat("old", 7000)}},
		{"assistant", map[string]any{"role": "assistant", "content": "old answer"}},
		{"user", map[string]any{"role": "user", "content": "recent request"}},
		{historyTypeToolCall, map[string]any{"type": historyTypeToolCall, "id": "c1", "name": "list_assets", "args": map[string]any{}}},
		{historyTypeToolResult, map[string]any{"type": historyTypeToolResult, "id": "c1", "text": "recent-result", "ok": true}},
	} {
		if err := storage.MsgInsert(ctx, row.ID, entry.kind, entry.payload, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, text := range []string{"continue", "check again"} {
		stream := &SliceStream{}
		if _, err := runner.Start(ctx, ChatArgs{ConversationID: row.ID, Message: text}, StaticStream(stream)); err != nil {
			t.Fatal(err)
		}
		events := waitClosed(t, stream)
		if done, failed := terminalCounts(events); done != 1 || failed != 0 {
			t.Fatalf("run failed: %+v", events[len(events)-1])
		}
	}
	inputs := chat.snapshotInputs()
	if len(inputs) < 2 {
		t.Fatal("missing second model request")
	}
	last := inputs[len(inputs)-1]
	content := flattenMessages(last)
	if !strings.Contains(content, "old progress") || !strings.Contains(content, "recent-result") || strings.Contains(content, "oldoldold") {
		t.Fatalf("unexpected restored history shape %v", messageShape(last))
	}
	if err := validateSummaryToolPairing(last); err != nil {
		t.Fatal(err)
	}
}

// Exercise both network adapters, including the model's tool declarations and
// the second request carrying the first turn's result. No external API is used.
func TestPiProviderToolRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind provider.Kind
	}{
		{"OpenAI", provider.KindOpenAI},
		{"Anthropic", provider.KindAnthropic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts, actions atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var body struct {
					Tools    json.RawMessage `json:"tools"`
					Messages json.RawMessage `json:"messages"`
				}
				n := attempts.Add(1)
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || !strings.Contains(string(body.Tools), `"list_assets"`) {
					http.Error(w, "missing tool declaration", http.StatusBadRequest)
					return
				}
				if n > 2 || n == 2 && (!strings.Contains(string(body.Messages), "from-inventory") || !strings.Contains(string(body.Messages), "call_inventory")) {
					http.Error(w, "missing tool response", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.kind == provider.KindOpenAI {
					if n == 1 {
						fmt.Fprint(w, `data: {"model":"m","choices":[{"delta":{"role":"assistant","tool_calls":[{"id":"call_inventory","index":0,"type":"function","function":{"name":"list_assets","arguments":"{"}}]}}]}

data: {"model":"m","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}

`)
					} else {
						fmt.Fprint(w, `data: {"model":"m","choices":[{"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}

`)
					}
					io.WriteString(w, "data: [DONE]\n\n")
					return
				}
				emit := func(name, fields string) {
					fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q%s}\n\n", name, name, fields)
				}
				emit("message_start", `,"message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":9,"output_tokens":1}}`)
				stop := "end_turn"
				if n == 1 {
					stop = "tool_use"
					emit("content_block_start", `,"index":0,"content_block":{"type":"tool_use","id":"call_inventory","name":"list_assets","input":{}}`)
				} else {
					emit("content_block_start", `,"index":0,"content_block":{"type":"text","text":""}`)
					emit("content_block_delta", `,"index":0,"delta":{"type":"text_delta","text":"done"}`)
				}
				emit("content_block_stop", `,"index":0`)
				emit("message_delta", fmt.Sprintf(`,"delta":{"stop_reason":%q},"usage":{"output_tokens":3}`, stop))
				emit("message_stop", "")
			}))
			defer server.Close()
			client, err := provider.NewClient(provider.Config{Kind: tc.kind, BaseURL: server.URL + "/v1", APIKey: "test", Model: "m", Stream: true, ContextWindow: 32768})
			if err != nil {
				t.Fatal(err)
			}
			chat, err := client.ChatModel(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			runner, _ := testRunner(t, chat, tools.Dependencies{ListAssets: func(context.Context) ([]tools.Asset, error) {
				actions.Add(1)
				return []tools.Asset{{ID: "asset", Name: "from-inventory", Kind: "ssh"}}, nil
			}}, 3)
			stream := &SliceStream{}
			startTestJob(t, runner, stream, "show inventory")
			events := waitClosed(t, stream)
			for _, event := range events {
				if event.Type == "done" && event.Answer == "done" && event.Turns == 2 && actions.Load() == 1 && attempts.Load() == 2 {
					return
				}
			}
			t.Fatalf("requests=%d actions=%d events=%+v", attempts.Load(), actions.Load(), events)
		})
	}
}

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Hello-CTF/NexTerm/internal/store"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
)

func TestPiHistorySmallWindowKeepsUnsummarizedTailOnFirstRequest(t *testing.T) {
	t.Parallel()
	rows := []store.MessageRow{
		historyTestRow("c", `{"role":"user","content":"`+strings.Repeat("x", 2500)+`"}`),
		historyTestRow("c", `{"role":"user","content":"recent request"}`),
		historyTestRow("c", `{"type":"toolCall","jobId":"A","id":"check","name":"read_file","args":{}}`),
		historyTestRow("c", `{"type":"toolResult","jobId":"A","id":"check","tool":"read_file","ok":true,"text":"recent file contents"}`),
	}
	chat := &compactionModel{generate: func(_ context.Context, input []*schema.Message) (*schema.Message, error) {
		if strings.Contains(flattenMessages(input), "recent file contents") {
			t.Fatal("the raw tail was also passed to the summary model")
		}
		return schema.AssistantMessage(strings.Repeat("summary", 20), nil), nil
	}}
	handler := newCompactionHandler(chat, 1024, nil)
	initial, summary, kept, err := handler.summarizeHistory(t.Context(), historyMessages(rows, "next"))
	if err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(map[string]any{"type": historyTypeSummary, "summary": summary, "keptMessages": kept})
	if err != nil {
		t.Fatal(err)
	}
	resumed := historyMessages(append(rows, historyTestRow("c", string(record))), "next")
	for _, input := range [][]*schema.Message{initial, resumed} {
		if _, orphaned, unanswered := repairHistory(input); orphaned != 0 || unanswered != 0 {
			t.Fatal("the cut split a tool batch")
		}
		if !strings.Contains(flattenMessages(input), "recent file contents") {
			t.Fatalf("missing raw tool result: %v", messageShape(input))
		}
	}
	if flattenMessages(initial) != flattenMessages(resumed) {
		t.Fatal("first and restored requests used different raw tails")
	}
}

func TestPiCompactionLargeToolArgumentsKeepNextBatch(t *testing.T) {
	t.Parallel()
	chat := &compactionModel{generate: func(_ context.Context, input []*schema.Message) (*schema.Message, error) {
		if strings.Contains(flattenMessages(input), "latest output") {
			t.Fatal("the newer tool batch fit the target and should have stayed raw")
		}
		return schema.AssistantMessage("earlier work", nil), nil
	}}
	handler := newCompactionHandler(chat, 2000, nil)
	after, _, err := handler.summarizeTurn(t.Context(), []*schema.Message{
		schema.UserMessage("check files"),
		toolCallMessage(namedToolCall("old", "write_file", `{"content":"`+strings.Repeat("x", 4500)+`"}`)),
		schema.ToolMessage("old output", "old"),
		toolCallMessage(namedToolCall("latest", "read_file", "{}")),
		schema.ToolMessage("latest output", "latest"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateSummaryToolPairing(after); err != nil {
		t.Fatal(err)
	}
	content := flattenMessages(after)
	if !strings.Contains(content, "latest output") || strings.Contains(content, "old output") {
		t.Fatalf("incorrect raw tail: %v", messageShape(after))
	}
}

func TestPiCompactionSplitsLongToolTurn(t *testing.T) {
	t.Parallel()
	chat := &compactionModel{generate: func(_ context.Context, input []*schema.Message) (*schema.Message, error) {
		if err := validateSummaryToolPairing(input); err != nil {
			return nil, err
		}
		return schema.AssistantMessage("Earlier diagnostics completed", nil), nil
	}}
	handler := newCompactionHandler(chat, 2000, nil)
	last := toolCallMessage(namedToolCall("a", "read_file", "{}"), namedToolCall("b", "read_file", "{}"))
	last.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{TotalTokens: 1900}, FinishReason: "tool_calls"}
	state := &adk.ChatModelAgentState{Messages: []*schema.Message{
		schema.SystemMessage("system"),
		schema.UserMessage("Verify config without writing files"),
		toolCallMessage(namedToolCall("skill", "load_skill", `{"name":"diagnosis"}`)),
		schema.ToolMessage("old instructions"+strings.Repeat("x", 2300), "skill"),
		toolCallMessage(namedToolCall("probe", "read_file", "{}")),
		schema.ToolMessage("old report"+strings.Repeat("y", 2300), "probe"),
		last,
		schema.ToolMessage("recent report A", "a"),
		schema.ToolMessage("recent report B", "b"),
	}}
	_, after, err := handler.BeforeModelRewriteState(t.Context(), state, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateSummaryToolPairing(after.Messages); err != nil {
		t.Fatal(err)
	}
	content := flattenMessages(after.Messages)
	for _, want := range []string{"system", "Verify config without writing files", "Loaded skills: diagnosis", "Earlier diagnostics completed", "recent report A", "recent report B"} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q from compacted context: %s", want, content)
		}
	}
	if strings.Contains(content, "old report") || strings.Contains(content, "old instructions") {
		t.Fatal("early tool outputs still present verbatim")
	}
	var inputs strings.Builder
	for _, chunk := range chat.snapshotGenerateInputs() {
		inputs.WriteString(flattenMessages(chunk))
	}
	if !strings.Contains(inputs.String(), "old report") || strings.Contains(inputs.String(), "recent report") {
		t.Fatal("summary input did not end at the tool batch boundary")
	}
	if reportedTotalTokens(last) != 1900 || handler.wantsSummary(after.Messages, nil) {
		t.Fatal("the old prompt usage was mutated or retriggered compaction")
	}
}

func TestPiRecoverOverflowBelowTrigger(t *testing.T) {
	t.Parallel()
	chat := &compactionModel{generate: func(_ context.Context, _ []*schema.Message) (*schema.Message, error) {
		return schema.AssistantMessage("The command succeeded", nil), nil
	}}
	handler := newCompactionHandler(chat, 128000, nil)
	state := &adk.ChatModelAgentState{Messages: []*schema.Message{
		schema.SystemMessage("terminal"),
		schema.UserMessage("inspect the latest output"),
		toolCallMessage(namedToolCall("large", "read_file", "{}")),
		schema.ToolMessage(strings.Repeat("log", 2000), "large"),
	}}
	if handler.wantsSummary(state.Messages, nil) {
		t.Fatal("fixture already exceeds the normal threshold")
	}
	after, err := handler.RecoverOverflow(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}
	if after == state || estimatedMessages(after.Messages) >= estimatedMessages(state.Messages) {
		t.Fatal("recovery did not reduce the request")
	}
	content := flattenMessages(after.Messages)
	if !strings.Contains(content, "The command succeeded") || !strings.Contains(content, "inspect the latest output") {
		t.Fatalf("recovery lost request or progress: %s", content)
	}
	if err := validateSummaryToolPairing(after.Messages); err != nil {
		t.Fatal(err)
	}
}

func TestPiRecoverOverflowDeclinesUnsafeRetries(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		fail bool
	}{
		{name: "larger summary"},
		{name: "failed summary", fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			chat := &compactionModel{generate: func(context.Context, []*schema.Message) (*schema.Message, error) {
				if test.fail {
					return nil, errors.New("unavailable")
				}
				return schema.AssistantMessage(strings.Repeat("summary", 100), nil), nil
			}}
			handler := newCompactionHandler(chat, 32000, func() { t.Error("unusable summary marked as applied") })
			state := &adk.ChatModelAgentState{Messages: []*schema.Message{
				schema.UserMessage("old"), schema.AssistantMessage("answer", nil), schema.UserMessage("current"),
			}}
			after, err := handler.RecoverOverflow(t.Context(), state)
			if err != nil || after != state {
				t.Fatalf("unusable summary allowed a retry, error = %v", err)
			}
		})
	}
}

func TestPiRecoverOverflowNeverSummarizesCurrentRequestAlone(t *testing.T) {
	t.Parallel()
	chat := &compactionModel{generate: func(context.Context, []*schema.Message) (*schema.Message, error) {
		t.Fatal("no earlier history available for a summary")
		return nil, nil
	}}
	handler := newCompactionHandler(chat, 32000, nil)
	state := &adk.ChatModelAgentState{Messages: []*schema.Message{
		schema.SystemMessage("system"), schema.UserMessage("current"),
	}}
	after, err := handler.RecoverOverflow(t.Context(), state)
	if err != nil || after != state {
		t.Fatalf("current request should remain untouched, error = %v", err)
	}
}

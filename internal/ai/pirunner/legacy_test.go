package pirunner

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type oldStore struct {
	mu   sync.Mutex
	data []byte
}

func (s *oldStore) Get(context.Context, string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data, s.data != nil, nil
}

func (s *oldStore) Set(_ context.Context, _ string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = data
	return nil
}

type oldModel struct {
	model.BaseChatModel
	ids    []string
	cancel func()
}

func (m *oldModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	if m.cancel != nil {
		m.cancel()
		var calls []schema.ToolCall
		for _, id := range m.ids {
			calls = append(calls, schema.ToolCall{ID: id, Type: "function", Function: schema.FunctionCall{Name: "probe", Arguments: "{}"}})
		}
		return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("", calls)}), nil
	}
	if len(input) != 3+len(m.ids) || input[0].Content != "start" || input[1].Content != "hello" || len(input[2].ToolCalls) != len(m.ids) {
		return nil, errors.New("lost original conversation")
	}
	for i, id := range m.ids {
		msg := input[3+i]
		if msg.ToolCallID != id || msg.ToolName != "probe" || msg.Content != "result:"+id {
			return nil, errors.New("tool results missing or in wrong order")
		}
	}
	return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("done", nil)}), nil
}

type legacyEvents struct {
	interrupts          map[string]string
	outputs             []string
	cancelled, finished bool
	err                 error
}

func readLegacy(iter *adk.AsyncIterator[*adk.AgentEvent]) legacyEvents {
	out := legacyEvents{interrupts: map[string]string{}}
	for {
		e, ok := iter.Next()
		if !ok {
			return out
		}
		if e.Err != nil {
			var cancel *adk.CancelError
			if errors.As(e.Err, &cancel) {
				out.cancelled = true
			} else {
				out.err = e.Err
			}
		}
		if e.Action != nil && e.Action.Interrupted != nil {
			for _, x := range e.Action.Interrupted.InterruptContexts {
				s, _ := x.Info.(string)
				out.interrupts[s] = x.ID
			}
		}
		if e.Output == nil || e.Output.MessageOutput == nil {
			continue
		}
		msg := e.Output.MessageOutput.Message
		if stream := e.Output.MessageOutput.MessageStream; stream != nil {
			var err error
			msg, err = schema.ConcatMessageStream(stream)
			if err != nil {
				out.err = err
				continue
			}
		}
		if msg != nil && msg.Role == schema.Tool {
			out.outputs = append(out.outputs, msg.ToolCallID)
		}
		if msg != nil && msg.Content == "done" {
			out.finished = true
		}
	}
}

func TestLegacyResume(t *testing.T) {
	for _, tc := range []struct {
		name  string
		asks  []string
		pause adk.CancelMode
	}{
		{name: "approval", asks: []string{"a"}},
		{name: "multiple", asks: []string{"a", "b", "c"}},
		{name: "before tools", pause: adk.CancelAfterChatModel},
		{name: "after tools", pause: adk.CancelAfterToolCalls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			ids := append(append([]string{"before"}, tc.asks...), "after")
			var mu sync.Mutex
			calls := map[string]int{}
			probe := probeTool(func(ctx context.Context, args string) (string, error) {
				id := compose.GetToolCallID(ctx)
				mu.Lock()
				calls[id]++
				mu.Unlock()
				if slices.Contains(tc.asks, id) {
					was, has, state := tool.GetInterruptState[string](ctx)
					if !was {
						return "", tool.StatefulInterrupt(ctx, "approve:"+id, "saved:"+id)
					}
					targeted, _, data := tool.GetResumeContext[string](ctx)
					if !has || !targeted || state != "saved:"+id || data != "allow:"+id {
						return "", errors.New("approval mismatch")
					}
				}
				return "result:" + id, nil
			})
			opt, cancel := adk.WithCancel()
			cm := &oldModel{ids: ids, cancel: func() {
				if tc.pause != 0 {
					cancel(adk.WithAgentCancelMode(tc.pause))
				}
			}}
			cfg := &adk.ChatModelAgentConfig{Name: "nexterm-ai", Model: cm, Instruction: "start", MaxIterations: 7}
			cfg.ToolsConfig.Tools = []tool.BaseTool{probe}
			cfg.ToolsConfig.ExecuteSequentially = true
			first, err := adk.NewChatModelAgent(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			store := &oldStore{}
			r := adk.NewRunner(ctx, adk.RunnerConfig{Agent: first, EnableStreaming: true, CheckPointStore: store})
			out := readLegacy(r.Query(ctx, "hello", opt, adk.WithCheckPointID("check")))
			if out.err != nil || out.cancelled != (tc.pause != 0) || len(out.interrupts) != len(tc.asks) {
				t.Fatalf("old events %+v", out)
			}
			cfg.Model = &oldModel{ids: ids}
			second, err := New(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			r = adk.NewRunner(ctx, adk.RunnerConfig{Agent: second, EnableStreaming: true, CheckPointStore: store})
			want := map[string]int{}
			for _, id := range ids {
				want[id] = 1
			}
			checkCalls := func() {
				t.Helper()
				mu.Lock()
				defer mu.Unlock()
				if !maps.Equal(calls, want) {
					t.Fatalf("calls %v, want %v", calls, want)
				}
			}
			if tc.pause != 0 {
				iter, err := r.Resume(ctx, "check")
				if err != nil {
					t.Fatal(err)
				}
				out = readLegacy(iter)
			} else {
				resume := func(target, id string) legacyEvents {
					t.Helper()
					iter, err := r.ResumeWithParams(ctx, "check", &adk.ResumeParams{Targets: map[string]any{target: "allow:" + id}})
					if err != nil {
						t.Fatal(err)
					}
					return readLegacy(iter)
				}
				if bad := resume("unknown", "a"); !errors.Is(bad.err, errLegacy) {
					t.Fatalf("bad target %+v", bad)
				}
				checkCalls()
				order := append([]string{tc.asks[len(tc.asks)-1]}, tc.asks[:len(tc.asks)-1]...)
				for i, id := range order {
					target := out.interrupts["approve:"+id]
					if target == "" {
						t.Fatalf("missing target %q in %+v", id, out)
					}
					out = resume(target, id)
					if out.err != nil || !slices.Equal(out.outputs, []string{id}) || len(out.interrupts) != min(1, len(order)-i-1) {
						t.Fatalf("resume %q: %+v", id, out)
					}
					want[id]++
					checkCalls()
				}
			}
			if out.err != nil || !out.finished {
				t.Fatalf("final events %+v", out)
			}
			checkCalls()
		})
	}
}

func TestLegacyMissingApproval(t *testing.T) {
	ctx := t.Context()
	probe := probeTool(func(context.Context, string) (string, error) {
		return "", errors.New("unapproved tool was called")
	})
	cfg := &adk.ChatModelAgentConfig{}
	cfg.ToolsConfig.Tools = []tool.BaseTool{probe}
	exec, err := newToolExecutor(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{agent: &agent{invoke: exec}, checkpoint: &checkpoint{LegacyResults: map[string]*schema.Message{}}}
	call := schema.ToolCall{ID: "lost", Function: schema.FunctionCall{Name: "probe", Arguments: "{}"}}
	if _, _, err := r.invokePending(ctx, call); !errors.Is(err, errLegacy) {
		t.Fatalf("missing approval was not blocked: %v", err)
	}
}

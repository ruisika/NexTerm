package pirunner

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type probeTool func(context.Context, string) (string, error)

func (probeTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "probe"}, nil
}

func (f probeTool) InvokableRun(ctx context.Context, args string, _ ...tool.Option) (string, error) {
	return f(ctx, args)
}

type probeGuard struct {
	*adk.BaseChatModelAgentMiddleware
}

func (probeGuard) WrapInvokableToolCall(_ context.Context, next adk.InvokableToolCallEndpoint, meta *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	return func(ctx context.Context, args string, opts ...tool.Option) (string, error) {
		if meta.Name != "probe" || meta.CallID != compose.GetToolCallID(ctx) {
			return "", errors.New("tool metadata does not match")
		}
		if args == "bad json" {
			return "blocked", nil
		}
		return next(ctx, args, opts...)
	}, nil
}

func TestToolExecutorDispatch(t *testing.T) {
	ctx := t.Context()
	probe := probeTool(func(ctx context.Context, args string) (string, error) {
		return compose.GetToolCallID(ctx) + ":" + args, nil
	})
	cfg := &adk.ChatModelAgentConfig{Handlers: []adk.ChatModelAgentMiddleware{probeGuard{&adk.BaseChatModelAgentMiddleware{}}}}
	cfg.ToolsConfig.Tools = []tool.BaseTool{probe}
	cfg.ToolsConfig.UnknownToolsHandler = func(ctx context.Context, name, _ string) (string, error) {
		return "missing:" + name + ":" + compose.GetToolCallID(ctx), nil
	}
	exec, err := newToolExecutor(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, name, args, want string }{
		{"first", "probe", `{"n": 9007199254740993}`, `first:{"n": 9007199254740993}`},
		{"second", "probe", "bad json", "blocked"},
		{"third", "unavailable", "{}", "missing:unavailable:third"},
	} {
		call := schema.ToolCall{ID: tc.id, Function: schema.FunctionCall{Name: tc.name, Arguments: tc.args}}
		msg, signal, err := exec(ctx, call)
		if err != nil || signal != nil || msg == nil || msg.Role != schema.Tool || msg.ToolCallID != tc.id || msg.ToolName != tc.name || msg.Content != tc.want {
			t.Fatalf("call %s: result=%+v, signal=%v, err=%v", tc.id, msg, signal, err)
		}
	}
}

func TestToolExecutorPreservesInterrupt(t *testing.T) {
	ctx := adk.AppendAddressSegment(t.Context(), adk.AddressSegmentAgent, "chat")
	probe := probeTool(func(ctx context.Context, _ string) (string, error) {
		return "", tool.StatefulInterrupt(ctx, "ask", "pending")
	})
	cfg := &adk.ChatModelAgentConfig{}
	cfg.ToolsConfig.Tools = []tool.BaseTool{probe}
	exec, err := newToolExecutor(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	call := schema.ToolCall{ID: "confirm", Function: schema.FunctionCall{Name: "probe", Arguments: "{}"}}
	msg, signal, err := exec(ctx, call)
	if msg != nil || signal == nil || err != nil {
		t.Fatalf("result=%+v, signal=%v, err=%v", msg, signal, err)
	}
	event := adk.CompositeInterrupt(ctx, nil, "agent state", signal)
	if event.Err != nil || event.Action == nil || event.Action.Interrupted == nil {
		t.Fatalf("missing composite interrupt: %+v", event)
	}
	targets := event.Action.Interrupted.InterruptContexts
	if len(targets) != 1 || targets[0].ID == "" || targets[0].Info != "ask" || !targets[0].IsRootCause {
		t.Fatalf("missing approval target: %+v", targets)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, next, err := exec(canceled, call); !errors.Is(err, context.Canceled) || next != nil {
		t.Fatalf("canceled call: signal=%v, err=%v", next, err)
	}
}

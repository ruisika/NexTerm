package pirunner

import (
	"context"
	"errors"
	"slices"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

// Pi schedules calls one at a time. Keep the original arguments in Go and
// let the existing tool node apply its guards and restore interrupted calls.
func newToolExecutor(ctx context.Context, cfg *adk.ChatModelAgentConfig) (func(context.Context, schema.ToolCall) (*schema.Message, *adk.InterruptSignal, error), error) {
	config := cfg.ToolsConfig.ToolsNodeConfig
	config.ToolCallMiddlewares = slices.Concat([]compose.ToolMiddleware{{Invokable: checkLegacyApproval}}, config.ToolCallMiddlewares)
	for _, handler := range cfg.Handlers {
		config.ToolCallMiddlewares = append(config.ToolCallMiddlewares, compose.ToolMiddleware{
			Invokable: wrapTool(handler),
		})
	}
	node, err := compose.NewToolNode(ctx, &config)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, call schema.ToolCall) (*schema.Message, *adk.InterruptSignal, error) {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// The node has its own checkpoint state. Sharing the agent's address
		// would let either state shadow the other during targeted resume.
		ctx = compose.AppendAddressSegment(ctx, compose.AddressSegmentNode, call.ID)
		results, err := node.Invoke(ctx, schema.AssistantMessage("", []schema.ToolCall{call}))
		if err != nil {
			var signal *adk.InterruptSignal
			if errors.As(err, &signal) {
				return nil, signal, nil
			}
			return nil, nil, err
		}
		if len(results) != 1 || results[0] == nil || results[0].ToolCallID != call.ID {
			return nil, nil, errors.New("unexpected Pi tool result for pending call")
		}
		adk.EnsureMessageID(results[0])
		return results[0], nil, nil
	}, nil
}

func wrapTool(handler adk.ChatModelAgentMiddleware) compose.InvokableToolMiddleware {
	return func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
		return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
			endpoint := func(ctx context.Context, args string, opts ...tool.Option) (string, error) {
				request := *input
				request.Arguments, request.CallOptions = args, opts
				output, err := next(ctx, &request)
				if err != nil {
					return "", err
				}
				return output.Result, nil
			}
			meta := &adk.ToolContext{Name: input.Name, CallID: input.CallID}
			wrapped, err := handler.WrapInvokableToolCall(ctx, endpoint, meta)
			if err != nil {
				return nil, err
			}
			result, err := wrapped(ctx, input.Arguments, input.CallOptions...)
			if err != nil {
				return nil, err
			}
			return &compose.ToolOutput{Result: result}, nil
		}
	}
}

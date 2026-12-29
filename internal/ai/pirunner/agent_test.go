package pirunner

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

type streamModel struct {
	model.BaseChatModel
	open func() *schema.StreamReader[*schema.Message]
}

func (m streamModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return m.open(), nil
}

func TestPiCancelWhileWaitingForNextFrame(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upstream, writer := schema.Pipe[*schema.Message](1)
	defer writer.Close()
	writer.Send(schema.AssistantMessage("partial", nil), nil)
	a, err := New(ctx, &adk.ChatModelAgentConfig{Name: "cancel", Model: streamModel{
		open: func() *schema.StreamReader[*schema.Message] { return upstream },
	}})
	if err != nil {
		t.Fatal(err)
	}
	iter := a.Run(ctx, &adk.AgentInput{Messages: []*schema.Message{schema.UserMessage("test")}, EnableStreaming: true})
	first, ok := iter.Next()
	if !ok || first.Output == nil {
		t.Fatalf("missing stream event: %+v", first)
	}
	s := first.Output.MessageOutput.MessageStream
	defer s.Close()
	if m, err := s.Recv(); err != nil || m.Content != "partial" {
		t.Fatalf("first frame %v %v", m, err)
	}
	cancel()
	stopped := make(chan error, 1)
	go func() {
		_, err := s.Recv()
		stopped <- err
	}()
	select {
	case <-time.After(2 * time.Second):
		t.Fatal("waiting for the upstream writer after cancel")
	case err := <-stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("received %v after cancel", err)
		}
	}
}

func TestPiFinalAnswerDoesNotLeavePendingPause(t *testing.T) {
	ctx := t.Context()
	var paused atomic.Bool
	a, err := New(ctx, &adk.ChatModelAgentConfig{Name: "pause", Model: streamModel{
		open: func() *schema.StreamReader[*schema.Message] {
			paused.Store(true)
			return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("finished", nil)})
		},
	}}, WithPause(paused.Load))
	if err != nil {
		t.Fatal(err)
	}
	iter := a.Run(ctx, &adk.AgentInput{Messages: []*schema.Message{schema.UserMessage("test")}})
	answer, ok := iter.Next()
	if !ok || answer.Output == nil || answer.Output.MessageOutput.Message.Content != "finished" {
		t.Fatalf("missing answer: %+v", answer)
	}
	if extra, ok := iter.Next(); ok {
		t.Fatalf("unexpected event after final answer: %+v", extra)
	}
}

func TestPiRejectsAmbiguousBatchBeforeAnyExecution(t *testing.T) {
	for _, id := range []string{"", "one"} {
		ctx := t.Context()
		var executed atomic.Bool
		calls := []schema.ToolCall{
			{ID: "one", Function: schema.FunctionCall{Name: "probe", Arguments: "{}"}},
			{ID: id, Function: schema.FunctionCall{Name: "probe", Arguments: "{}"}},
		}
		cfg := &adk.ChatModelAgentConfig{Name: "duplicate", Model: streamModel{
			open: func() *schema.StreamReader[*schema.Message] {
				return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("", calls)})
			},
		}}
		cfg.ToolsConfig.Tools = []tool.BaseTool{probeTool(func(context.Context, string) (string, error) {
			executed.Store(true)
			return "ran", nil
		})}
		a, err := New(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		iter := a.Run(ctx, &adk.AgentInput{Messages: []*schema.Message{schema.UserMessage("test")}})
		event, ok := iter.Next()
		if !ok || event.Err == nil || executed.Load() {
			t.Fatalf("ambiguous batch for id %q: %+v", id, event)
		}
	}
}

func TestPiCancelWithUnreadOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upstream, writer := schema.Pipe[*schema.Message](0)
	defer writer.Close()
	a, err := New(ctx, &adk.ChatModelAgentConfig{Name: "unread", Model: streamModel{
		open: func() *schema.StreamReader[*schema.Message] { return upstream },
	}})
	if err != nil {
		t.Fatal(err)
	}
	iter := a.Run(ctx, &adk.AgentInput{Messages: []*schema.Message{schema.UserMessage("test")}, EnableStreaming: true})
	event, ok := iter.Next()
	if !ok || event.Output == nil {
		t.Fatalf("missing stream: %+v", event)
	}
	defer event.Output.MessageOutput.MessageStream.Close()
	// Fill the output, block the dispatcher, then occupy the reader.
	for range outputBuffer + 2 {
		if writer.Send(schema.AssistantMessage("frame", nil), nil) {
			t.Fatal("upstream closed before cancellation")
		}
	}
	cancel()
	next := make(chan *adk.AgentEvent, 1)
	go func() {
		e, _ := iter.Next()
		next <- e
	}()
	select {
	case e := <-next:
		if e == nil || !errors.Is(e.Err, context.Canceled) {
			t.Fatalf("expected cancellation, got %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation blocked on unread output")
	}
}

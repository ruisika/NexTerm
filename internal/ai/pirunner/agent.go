// Package pirunner adapts Pi's agent loop to NexTerm's streaming model,
// permission-checked tools and durable ADK event/checkpoint contracts.
package pirunner

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Hello-CTF/NexTerm/internal/ai/picore"
	"github.com/Hello-CTF/NexTerm/internal/ai/provider"
	"github.com/Hello-CTF/NexTerm/internal/msg"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type agent struct {
	cfg    *adk.ChatModelAgentConfig
	infos  []*schema.ToolInfo
	invoke func(context.Context, schema.ToolCall) (*schema.Message, *adk.InterruptSignal, error)
	paused func() bool
}

type Option func(*agent)

// WithPause requests a resumable safe point between model and tool calls.
func WithPause(paused func() bool) Option { return func(a *agent) { a.paused = paused } }

func New(ctx context.Context, cfg *adk.ChatModelAgentConfig, opts ...Option) (adk.ResumableAgent, error) {
	if cfg == nil || cfg.Model == nil {
		return nil, errors.New("missing chat model")
	}
	a := &agent{cfg: cfg}
	for _, opt := range opts {
		opt(a)
	}
	for _, t := range cfg.ToolsConfig.Tools {
		info, err := t.Info(ctx)
		if err != nil {
			return nil, err
		}
		a.infos = append(a.infos, info)
	}
	var err error
	a.invoke, err = newToolExecutor(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (a *agent) Name(context.Context) string        { return a.cfg.Name }
func (a *agent) Description(context.Context) string { return a.cfg.Description }

// A checkpoint stores the exact unconsumed tail of a tool batch. Restoring
// presents that tail to Pi once, without re-querying the model or replaying
// calls that already completed.
type checkpoint struct {
	LegacyConfirmations map[string]legacyConfirmation
	LegacyResults       map[string]*schema.Message
	Messages            []*schema.Message
	Pending             []schema.ToolCall
	Turns               int
	Terminate           bool
	Truncated           bool
}

func init() { schema.RegisterName[*checkpoint]("nexterm_pi_checkpoint_v1") }

func (a *agent) Run(ctx context.Context, input *adk.AgentInput, _ ...adk.AgentRunOption) *adk.AsyncIterator[*adk.AgentEvent] {
	state := &checkpoint{}
	if a.cfg.Instruction != "" {
		state.Messages = append(state.Messages, schema.SystemMessage(a.cfg.Instruction))
	}
	state.Messages = append(state.Messages, input.Messages...)
	return a.start(ctx, state, input.EnableStreaming)
}

func (a *agent) Resume(ctx context.Context, info *adk.ResumeInfo, _ ...adk.AgentRunOption) *adk.AsyncIterator[*adk.AgentEvent] {
	state, _ := info.InterruptState.(*checkpoint)
	var err error
	if data, ok := info.InterruptState.([]byte); ok {
		state, err = a.legacyCheckpoint(ctx, data, info.InterruptInfo)
	}
	if state == nil || err != nil {
		if err == nil {
			err = errors.New("invalid Pi checkpoint")
		}
		iter, gen := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
		gen.Send(&adk.AgentEvent{Err: err})
		gen.Close()
		return iter
	}
	return a.start(ctx, state, info.EnableStreaming)
}

type run struct {
	*agent
	*checkpoint
	send      func(*adk.AgentEvent)
	streaming bool
}

func (a *agent) start(ctx context.Context, state *checkpoint, streaming bool) *adk.AsyncIterator[*adk.AgentEvent] {
	iter, gen := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
	go func() {
		defer gen.Close()
		defer func() {
			if v := recover(); v != nil {
				gen.Send(&adk.AgentEvent{Err: fmt.Errorf("Pi runtime: %v", v)})
			}
		}()
		r := &run{agent: a, checkpoint: state, send: gen.Send, streaming: streaming}
		err := picore.Run(ctx, picore.Hooks{Model: r.model, Tool: r.tool, Truncated: r.truncated})
		if err != nil && !errors.Is(err, errSuspended) {
			gen.Send(&adk.AgentEvent{Err: err})
		}
	}()
	return iter
}

var errSuspended = errors.New("suspended")

func (r *run) safePoint(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.paused != nil && r.paused() {
		r.send(adk.StatefulInterrupt(ctx, nil, r.checkpoint))
		return errSuspended
	}
	return nil
}

func (r *run) model(ctx context.Context) (picore.Turn, error) {
	if err := r.safePoint(ctx); err != nil {
		return picore.Turn{}, err
	}
	if len(r.Pending) == 0 {
		limit := r.cfg.MaxIterations
		if limit <= 0 {
			limit = 20
		}
		if r.Turns >= limit {
			return picore.Turn{}, adk.ErrExceedMaxIterations
		}
		if err := r.request(ctx); err != nil {
			return picore.Turn{}, err
		}
	}
	turn := picore.Turn{Truncated: r.Truncated}
	for _, c := range r.Pending {
		turn.Calls = append(turn.Calls, picore.Call{ID: c.ID, Name: c.Function.Name})
	}
	return turn, nil
}

type overflowHandler interface {
	RecoverOverflow(context.Context, *adk.ChatModelAgentState) (*adk.ChatModelAgentState, error)
}

const outputBuffer = 16

// ADK keeps its own copies of the stream. A consumer that exits early
// cannot close the underlying pipe on its own. Drain a private reader on
// cancellation to unblock a pending Send and let the writer publish EOF.
func (r *run) output(ctx context.Context) (*schema.StreamWriter[*schema.Message], func()) {
	reader, writer := schema.Pipe[*schema.Message](outputBuffer)
	copies := reader.Copy(2)
	stop := context.AfterFunc(ctx, func() {
		defer copies[0].Close()
		for {
			if _, err := copies[0].Recv(); err != nil {
				return
			}
		}
	})
	r.send(adk.EventFromMessage(nil, copies[1], schema.Assistant, ""))
	return writer, func() {
		writer.Close()
		if stop() {
			copies[0].Close()
		}
	}
}

func (r *run) request(ctx context.Context) error {
	state := &adk.ChatModelAgentState{Messages: r.Messages, ToolInfos: r.infos}
	mc := &adk.ModelContext{Tools: r.infos}
	var recoverer overflowHandler
	var err error
	for _, h := range r.cfg.Handlers {
		if c, ok := h.(overflowHandler); ok {
			recoverer = c
		}
		ctx, state, err = h.BeforeModelRewriteState(ctx, state, mc)
		if err != nil {
			return err
		}
	}
	// Publish one stream per logical turn, including a retry that yielded
	// no frames. This also delivers queued steers before the first token.
	var writer *schema.StreamWriter[*schema.Message]
	if r.streaming {
		var finish func()
		writer, finish = r.output(ctx)
		defer finish()
	}
	message, started, err := r.stream(ctx, state, writer)
	// Retrying an untouched model request cannot repeat any executed tools.
	if !started && recoverer != nil && provider.IsContextOverflow(err) && ctx.Err() == nil {
		next, recoveryErr := recoverer.RecoverOverflow(ctx, state)
		if recoveryErr != nil {
			return recoveryErr
		}
		if next != nil && next != state {
			state = next
			message, started, err = r.stream(ctx, state, writer)
		}
	}
	if err != nil {
		if writer != nil && started {
			writer.Send(nil, err)
		}
		return err
	}
	if message == nil {
		return errors.New("model returned an empty stream")
	}
	seen := make(map[string]bool, len(message.ToolCalls))
	for _, call := range message.ToolCalls {
		if call.ID == "" {
			err = msg.New("The model returned an empty tool call ID")
		} else if seen[call.ID] {
			err = msg.New("The model repeated a tool call ID. No tools in this batch ran.")
		}
		if err != nil {
			if writer != nil {
				writer.Send(nil, err)
			}
			return err
		}
		seen[call.ID] = true
	}
	if !r.streaming {
		r.send(adk.EventFromMessage(message, nil, schema.Assistant, ""))
	}
	state.Messages = append(state.Messages, message)
	for i := len(r.cfg.Handlers) - 1; i >= 0; i-- {
		ctx, state, err = r.cfg.Handlers[i].AfterModelRewriteState(ctx, state, mc)
		if err != nil {
			return err
		}
	}
	r.Messages = state.Messages
	r.Turns++
	r.Pending = message.ToolCalls
	r.Truncated = message.ResponseMeta != nil && message.ResponseMeta.FinishReason == "length"
	return nil
}

// A provider can block while opening a stream or waiting for any subsequent
// frame. One goroutine owns the reader, even after cancellation. Only the
// run itself can publish frames or dispatch calls, never a late provider.
func (r *run) stream(ctx context.Context, state *adk.ChatModelAgentState, writer *schema.StreamWriter[*schema.Message]) (*schema.Message, bool, error) {
	type part struct {
		frame *schema.Message
		err   error
	}
	ready := make(chan part)
	chat := r.cfg.Model
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		var err error
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("model stream: %v", v)
			}
			select {
			case ready <- part{err: err}:
			case <-ctx.Done():
			}
		}()
		var reader *schema.StreamReader[*schema.Message]
		reader, err = chat.Stream(ctx, state.Messages, model.WithTools(state.ToolInfos))
		if reader != nil {
			defer reader.Close()
		} else if err == nil {
			err = errors.New("model did not return a stream")
		}
		for err == nil && ctx.Err() == nil {
			var frame *schema.Message
			frame, err = reader.Recv()
			if err != nil {
				return
			}
			if frame == nil {
				err = errors.New("model returned an empty chunk")
				return
			}
			select {
			case ready <- part{frame: frame}:
			case <-ctx.Done():
				return
			}
		}
	}()
	var frames []*schema.Message
	for {
		select {
		case <-ctx.Done():
			return nil, len(frames) > 0, ctx.Err()
		case p := <-ready:
			if err := ctx.Err(); err != nil {
				return nil, len(frames) > 0, err
			}
			if p.frame == nil {
				if len(frames) == 0 || (p.err != nil && !errors.Is(p.err, io.EOF)) {
					return nil, len(frames) > 0, p.err
				}
				m, err := schema.ConcatMessages(frames)
				return m, true, err
			}
			if writer != nil {
				writer.Send(p.frame, nil)
			}
			frames = append(frames, p.frame)
		}
	}
}

func (r *run) next(c picore.Call) (schema.ToolCall, error) {
	if len(r.Pending) == 0 || r.Pending[0].ID != c.ID || r.Pending[0].Function.Name != c.Name {
		return schema.ToolCall{}, errors.New("Pi tool call does not match the pending model response")
	}
	return r.Pending[0], nil
}

func (r *run) tool(ctx context.Context, c picore.Call) (bool, error) {
	if err := r.safePoint(ctx); err != nil {
		return false, err
	}
	call, err := r.next(c)
	if err != nil {
		return false, err
	}
	result, signal, err := r.invokePending(ctx, call)
	if err != nil {
		return false, err
	}
	if signal != nil {
		r.send(adk.CompositeInterrupt(ctx, nil, r.checkpoint, signal))
		return false, errSuspended
	}
	r.recordTool(result)
	r.Terminate = r.Terminate || r.cfg.ToolsConfig.ReturnDirectly[c.Name]
	return r.Terminate, nil
}

func (r *run) recordTool(m *schema.Message) {
	r.Messages = append(r.Messages, m)
	r.Pending = r.Pending[1:]
	r.appendLegacyResults()
	r.send(adk.EventFromMessage(m, nil, schema.Tool, m.ToolName))
}

func (r *run) truncated(ctx context.Context, c picore.Call) error {
	if _, err := r.next(c); err != nil {
		return err
	}
	for _, h := range r.cfg.Handlers {
		if reject, ok := h.(interface{ TruncatedToolResult(string) string }); ok {
			r.recordTool(schema.ToolMessage(reject.TruncatedToolResult(c.Name), c.ID, schema.WithToolName(c.Name)))
			return nil
		}
	}
	return errors.New("tool arguments truncated by model output limit")
}

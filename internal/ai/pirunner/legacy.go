package pirunner

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"slices"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

// Only the previous ADK's persisted fields needed for continuation are read.
// No model or tool is invoked while translating the checkpoint.
type legacyGraph struct {
	State             any
	SubGraphs         map[string]*legacyGraph
	RerunNodes        []string
	Inputs            map[string]any
	InterruptID2Addr  map[string]compose.Address
	InterruptID2State map[string]legacyState
}
type legacyState struct{ State any }
type legacyBatch struct {
	Input         *schema.Message
	ExecutedTools map[string]string
	RerunTools    []string
}
type legacyConfirmation struct{ Info, State any }

var errLegacy = errors.New("unsupported or inconsistent suspended agent checkpoint")

func (a *agent) legacyCheckpoint(ctx context.Context, data []byte, info *adk.InterruptInfo) (*checkpoint, error) {
	var old legacyGraph
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&old); err != nil || len(old.SubGraphs) != 1 || len(old.RerunNodes) != 1 {
		return nil, errLegacy
	}
	sub := old.SubGraphs[old.RerunNodes[0]]
	if sub == nil || len(sub.RerunNodes) != 1 {
		return nil, errLegacy
	}
	state, ok := sub.State.(*adk.State)
	if !ok || state == nil || state.AgentName != a.cfg.Name || len(state.Messages) == 0 || state.RemainingIterations < 0 {
		return nil, errLegacy
	}
	for _, m := range state.Messages {
		if m == nil {
			return nil, errLegacy
		}
	}
	last := state.Messages[len(state.Messages)-1]
	limit := a.cfg.MaxIterations
	if limit <= 0 {
		limit = 20
	}
	next := &checkpoint{Messages: state.Messages, Turns: max(1, limit-state.RemainingIterations)}
	addr := compose.GetCurrentAddress(ctx)
	prefix := append(slices.Clone(addr),
		compose.AddressSegment{Type: compose.AddressSegmentRunnable, ID: a.cfg.Name},
		compose.AddressSegment{Type: compose.AddressSegmentNode, ID: old.RerunNodes[0]},
		compose.AddressSegment{Type: compose.AddressSegmentNode, ID: sub.RerunNodes[0]})
	var node legacyState
	found := false
	for id, path := range old.InterruptID2Addr {
		if path.Equals(prefix) {
			if found {
				return nil, errLegacy
			}
			node, found = old.InterruptID2State[id]
		}
	}
	if !found {
		return nil, errLegacy
	}
	switch sub.RerunNodes[0] {
	case "AfterToolCallsCancelCheck":
		if last.Role != schema.Tool || node.State != nil || state.HasReturnDirectly {
			return nil, errLegacy
		}
		return next, nil
	case "CancelCheck":
		saved, ok := node.State.(*schema.Message)
		if !ok || !sameCalls(saved, last) {
			return nil, errLegacy
		}
		next.Pending = last.ToolCalls
		next.Truncated = last.ResponseMeta != nil && last.ResponseMeta.FinishReason == "length"
		return next, nil
	case "ToolNode":
		if info == nil || node.State == nil || last.ResponseMeta != nil && last.ResponseMeta.FinishReason == "length" {
			return nil, errLegacy
		}
	default:
		return nil, errLegacy
	}
	// The runner persists projected interrupt contexts only in the nested
	// ChatModelAgentInterruptInfo. The outer event's contexts are transient.
	modelInfo, ok := info.Data.(*adk.ChatModelAgentInterruptInfo)
	if !ok || modelInfo == nil || modelInfo.Info == nil || !bytes.Equal(modelInfo.Data, data) {
		return nil, errLegacy
	}
	targets := modelInfo.Info.InterruptContexts
	// The node state is a private struct behind an interface. Gob can project
	// its exported fields without relying on reflection or unsafe casts.
	var batch legacyBatch
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(node.State); err != nil {
		return nil, errLegacy
	}
	if err := gob.NewDecoder(&buf).Decode(&batch); err != nil || !sameCalls(batch.Input, last) || len(batch.RerunTools) == 0 || len(batch.RerunTools) != len(targets) {
		return nil, errLegacy
	}
	next.Terminate = state.HasReturnDirectly
	next.LegacyResults = map[string]*schema.Message{}
	next.LegacyConfirmations = map[string]legacyConfirmation{}
	ids := map[string]string{}
	for _, target := range targets {
		if target == nil || target.Info == nil || !target.IsRootCause || target.ID == "" {
			return nil, errLegacy
		}
		path := old.InterruptID2Addr[target.ID]
		if len(path) != len(prefix)+1 || !path[:len(prefix)].Equals(prefix) {
			return nil, errLegacy
		}
		seg := path[len(prefix)]
		if seg.Type != compose.AddressSegmentTool || !target.Address.Equals(path) || ids[seg.SubID] != "" || old.InterruptID2State[target.ID].State == nil {
			return nil, errLegacy
		}
		ids[seg.SubID] = target.ID
		next.LegacyConfirmations[seg.SubID] = legacyConfirmation{Info: target.Info, State: old.InterruptID2State[target.ID].State}
	}
	for _, call := range last.ToolCalls {
		if out, done := batch.ExecutedTools[call.ID]; done {
			next.LegacyResults[call.ID] = schema.ToolMessage(out, call.ID, schema.WithToolName(call.Function.Name))
			adk.EnsureMessageID(next.LegacyResults[call.ID])
			delete(batch.ExecutedTools, call.ID)
			continue
		}
		key, ok := ids[call.ID]
		if !ok || !slices.Contains(batch.RerunTools, call.ID) || old.InterruptID2Addr[key][len(prefix)].ID != call.Function.Name {
			return nil, errLegacy
		}
		if !slices.ContainsFunc(a.infos, func(info *schema.ToolInfo) bool { return info != nil && info.Name == call.Function.Name }) {
			return nil, errLegacy
		}
		next.Pending = append(next.Pending, call)
	}
	if len(next.Pending) != len(ids) || len(batch.ExecutedTools) != 0 {
		return nil, errLegacy
	}
	if err := next.restoreApproval(ctx, ids); err != nil {
		return nil, err
	}
	return next, nil
}

func sameCalls(a, b *schema.Message) bool {
	if a == nil || a.Role != schema.Assistant || b.Role != schema.Assistant || len(a.ToolCalls) == 0 || len(a.ToolCalls) != len(b.ToolCalls) {
		return false
	}
	seen := map[string]bool{}
	for i, c := range a.ToolCalls {
		if c.ID == "" || seen[c.ID] || c.ID != b.ToolCalls[i].ID || c.Function != b.ToolCalls[i].Function {
			return false
		}
		seen[c.ID] = true
	}
	return true
}

// ADK stores the answer in the resume context keyed by the old interrupt UUID.
// Select it before scheduling anything. Other interrupted calls must ask again.
func (c *checkpoint) restoreApproval(ctx context.Context, ids map[string]string) error {
	parent := compose.GetCurrentAddress(ctx)
	selectors := map[string]compose.Address{}
	for _, id := range ids {
		selectors[id] = append(slices.Clone(parent), compose.AddressSegment{Type: compose.AddressSegmentNode, ID: id})
	}
	if err := loadLegacyState(ctx, selectors, nil); err != nil {
		return err
	}
	for i, call := range c.Pending {
		id := ids[call.ID]
		selectCtx := compose.AppendAddressSegment(ctx, compose.AddressSegmentNode, id)
		_, answered, data := compose.GetResumeContext[string](selectCtx)
		if !answered {
			continue
		}
		// Reading a target consumes that ID. Restore its exact state at the
		// new tool address with a fresh one-use ID for the same response.
		key := "pi-resume-" + id
		target := legacyToolAddress(ctx, call)
		state := c.LegacyConfirmations[call.ID]
		ctx = compose.ResumeWithData(ctx, key, data)
		if err := loadLegacyState(ctx, map[string]compose.Address{key: target}, map[string]legacyState{key: {State: state.State}}); err != nil {
			return err
		}
		delete(c.LegacyConfirmations, call.ID)
		copy(c.Pending[1:i+1], c.Pending[:i])
		c.Pending[0] = call
		return nil
	}
	return errLegacy
}

// A read-only passthrough restores interrupt state into the ADK runner's
// shared resume context using compose's public checkpoint loader.
func loadLegacyState(ctx context.Context, addresses map[string]compose.Address, states map[string]legacyState) error {
	cp := legacyGraph{Inputs: map[string]any{"restore": true}, InterruptID2Addr: addresses, InterruptID2State: states}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(cp); err != nil {
		return err
	}
	store := legacyImport(buf.Bytes())
	chain, err := compose.NewChain[bool, bool]().AppendPassthrough(compose.WithNodeKey("restore")).Compile(ctx, compose.WithSerializer(store), compose.WithCheckPointStore(store))
	if err != nil {
		return err
	}
	restored, err := chain.Invoke(ctx, false, compose.WithCheckPointID("restore"))
	if err != nil {
		return err
	}
	if !restored {
		return errLegacy
	}
	return nil
}

type legacyImport []byte

func (v legacyImport) Get(context.Context, string) ([]byte, bool, error) { return v, true, nil }
func (legacyImport) Set(context.Context, string, []byte) error           { return errLegacy }
func (legacyImport) Marshal(any) ([]byte, error)                         { return nil, errLegacy }
func (legacyImport) Unmarshal(data []byte, out any) error {
	return gob.NewDecoder(bytes.NewReader(data)).Decode(out)
}

func legacyToolAddress(ctx context.Context, call schema.ToolCall) compose.Address {
	return append(slices.Clone(compose.GetCurrentAddress(ctx)),
		compose.AddressSegment{Type: compose.AddressSegmentNode, ID: call.ID},
		compose.AddressSegment{Type: compose.AddressSegmentTool, ID: call.Function.Name, SubID: call.ID})
}

type requireLegacyApproval struct{}

// A pause between migrating a checkpoint and consuming its answer can lose
// the transient ADK context. Never run such a tool as a fresh call.
func checkLegacyApproval(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
	return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
		if ctx.Value(requireLegacyApproval{}) != nil {
			_, hasState, _ := compose.GetInterruptState[any](ctx)
			_, answered, _ := compose.GetResumeContext[string](ctx)
			if !hasState || !answered {
				return nil, errLegacy
			}
		}
		return next(ctx, input)
	}
}

func (r *run) invokePending(ctx context.Context, call schema.ToolCall) (*schema.Message, *adk.InterruptSignal, error) {
	pending, ok := r.LegacyConfirmations[call.ID]
	if !ok {
		if r.LegacyResults != nil {
			ctx = context.WithValue(ctx, requireLegacyApproval{}, true)
		}
		return r.invoke(ctx, call)
	}
	delete(r.LegacyConfirmations, call.ID)
	var signal *adk.InterruptSignal
	if !errors.As(compose.StatefulInterrupt(ctx, pending.Info, pending.State), &signal) {
		return nil, nil, errLegacy
	}
	signal.Address = legacyToolAddress(ctx, call)
	return nil, signal, nil
}

// The previous runner finished siblings even after a call interrupted.
// Keep their results for model history without executing or emitting them twice.
func (c *checkpoint) appendLegacyResults() {
	if c.LegacyResults == nil {
		return
	}
	i := len(c.Messages) - 1
	m := c.Messages[i]
	c.LegacyResults[m.ToolCallID] = m
	c.Messages = c.Messages[:i]
	if len(c.Pending) > 0 {
		return
	}
	for _, call := range c.Messages[i-1].ToolCalls {
		c.Messages = append(c.Messages, c.LegacyResults[call.ID])
	}
	c.LegacyResults = nil
}

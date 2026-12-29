// Package picore embeds Pi Agent Core's turn loop for all NexTerm hosts.
package picore

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"sync"

	"github.com/dop251/goja"
)

//go:generate node generate.mjs

//go:embed loop.gen.js
var source string

// A compiled program is immutable. Each invocation gets isolated JS globals.
var program = sync.OnceValues(func() (*goja.Program, error) {
	return goja.Compile("loop.gen.js", source, true)
})

func invoke(vm *goja.Runtime, name string, args ...goja.Value) (goja.Value, error) {
	compiled, err := program()
	if err != nil {
		return nil, fmt.Errorf("pi: compile loop: %w", err)
	}
	if _, err := vm.RunProgram(compiled); err != nil {
		return nil, fmt.Errorf("pi: load loop: %w", err)
	}
	fn, ok := goja.AssertFunction(vm.Get("pi").ToObject(vm).Get(name))
	if !ok {
		return nil, fmt.Errorf("pi: missing export %s", name)
	}
	return fn(goja.Undefined(), args...)
}

// Entry describes one projected message, without its text or tool arguments.
type Entry struct {
	Role   string
	Tokens int
}

// FindCutPoint selects the first retained message using Pi Coding Agent's
// findCutPoint. The budget is a target: a trailing tool result must stay with
// its assistant call even when that pair alone exceeds the requested budget.
func FindCutPoint(entries []Entry, keepRecentTokens int) (int, error) {
	if keepRecentTokens < 0 {
		return 0, errors.New("pi: negative retention budget")
	}
	for i, e := range entries {
		if e.Tokens < 0 || (e.Role != "user" && e.Role != "assistant" && e.Role != "toolResult") {
			return 0, fmt.Errorf("pi: invalid projected entry %d", i)
		}
	}
	if len(entries) == 0 {
		return 0, nil
	}
	vm := goja.New()
	value, err := invoke(vm, "firstKept", vm.ToValue(entries), vm.ToValue(keepRecentTokens))
	if err != nil {
		return 0, fmt.Errorf("pi: select cut point: %w", err)
	}
	return int(value.ToInteger()), nil
}

// Call refers to a request whose arguments stay in the host's turn state.
type Call struct {
	ID, Name string
}

type Turn struct {
	Calls     []Call
	Truncated bool
}

// Hooks are synchronous. A successful Tool requesting termination still allows
// the rest of its batch to run. Any error, including an approval interrupt,
// stops dispatch immediately. The caller owns the turn budget and checkpoint.
type Hooks struct {
	Model     func(context.Context) (Turn, error)
	Tool      func(context.Context, Call) (terminate bool, err error)
	Truncated func(context.Context, Call) error
}

func Run(ctx context.Context, hooks Hooks) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if hooks.Model == nil {
		return errors.New("pi: missing model hook")
	}
	vm := goja.New()
	// Pi converts JS tool exceptions to model-visible tool errors. Interrupt
	// the VM for host errors so an approval or cancellation can never be
	// swallowed and no later tool in the batch is started.
	var stopped error
	stop := func(err error) {
		stopped = err
		vm.Interrupt(nil)
	}
	host := map[string]any{
		"Model": func() Turn {
			if err := ctx.Err(); err != nil {
				stop(err)
				return Turn{}
			}
			turn, err := hooks.Model(ctx)
			if err != nil {
				stop(err)
			}
			return turn
		},
		"Tool": func(id, name string) bool {
			if err := ctx.Err(); err != nil {
				stop(err)
				return false
			}
			if hooks.Tool == nil {
				stop(errors.New("pi: missing tool hook"))
				return false
			}
			end, err := hooks.Tool(ctx, Call{ID: id, Name: name})
			if err != nil {
				stop(err)
			}
			return end
		},
		"Truncated": func(id, name string) {
			if err := ctx.Err(); err != nil {
				stop(err)
				return
			}
			if hooks.Truncated == nil {
				stop(errors.New("pi: missing truncated call hook"))
				return
			}
			if err := hooks.Truncated(ctx, Call{ID: id, Name: name}); err != nil {
				stop(err)
			}
		},
	}
	value, err := invoke(vm, "run", vm.ToValue(host))
	if stopped != nil {
		return stopped
	}
	if err != nil {
		return fmt.Errorf("pi: run loop: %w", err)
	}
	// Goja drains the promise queue before returning. No hook schedules work
	// outside the VM, so a pending promise indicates a broken host boundary.
	promise, ok := value.Export().(*goja.Promise)
	if !ok || promise.State() == goja.PromiseStatePending {
		return errors.New("pi: loop did not settle")
	}
	if promise.State() == goja.PromiseStateRejected {
		return fmt.Errorf("pi: loop rejected: %s", promise.Result().String())
	}
	return ctx.Err()
}

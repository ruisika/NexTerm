package picore

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestPiDispatch(t *testing.T) {
	calls := []Call{{"1", "read"}, {"2", "read"}, {"3", "write"}}
	var executed, truncated []Call
	turns := []Turn{{Calls: calls, Truncated: true}, {Calls: calls}, {}}
	err := Run(t.Context(), Hooks{
		Model: func(context.Context) (Turn, error) {
			if len(turns) == 0 {
				return Turn{}, errors.New("unexpected continuation")
			}
			next := turns[0]
			turns = turns[1:]
			return next, nil
		},
		Tool: func(_ context.Context, call Call) (bool, error) {
			executed = append(executed, call)
			return false, nil
		},
		Truncated: func(_ context.Context, call Call) error {
			truncated = append(truncated, call)
			return nil
		},
	})
	if err != nil || len(turns) != 0 || !slices.Equal(executed, calls) || !slices.Equal(truncated, calls) {
		t.Fatalf("pending=%v executed=%v truncated=%v err=%v", turns, executed, truncated, err)
	}
}

func TestPiReturnDirectFinishesWholeBatch(t *testing.T) {
	calls := []Call{{"a", "done"}, {"b", "second"}}
	var executed []Call
	err := Run(t.Context(), Hooks{
		Model: func(context.Context) (Turn, error) {
			if len(executed) != 0 {
				return Turn{}, errors.New("unexpected continuation")
			}
			return Turn{Calls: calls}, nil
		},
		Tool: func(_ context.Context, call Call) (bool, error) {
			executed = append(executed, call)
			return call.Name == "done", nil
		},
	})
	if err != nil || !slices.Equal(executed, calls) {
		t.Fatalf("executed=%v err=%v", executed, err)
	}
}

func TestPiHostInterruption(t *testing.T) {
	interrupted := errors.New("waiting for approval")
	for _, phase := range []string{"model", "tool", "truncated"} {
		t.Run(phase, func(t *testing.T) {
			calls := []Call{{"a", "first"}, {"b", "second"}}
			var attempted []Call
			err := Run(t.Context(), Hooks{
				Model: func(context.Context) (Turn, error) {
					if len(attempted) > 0 {
						return Turn{}, errors.New("unexpected continuation")
					}
					if phase == "model" {
						return Turn{}, interrupted
					}
					return Turn{Calls: calls, Truncated: phase == "truncated"}, nil
				},
				Tool: func(_ context.Context, call Call) (bool, error) {
					attempted = append(attempted, call)
					return false, interrupted
				},
				Truncated: func(_ context.Context, call Call) error {
					attempted = append(attempted, call)
					return interrupted
				},
			})
			want := calls[:1]
			if phase == "model" {
				want = nil
			}
			if err != interrupted || !slices.Equal(attempted, want) {
				t.Fatalf("attempted=%v err=%v", attempted, err)
			}
		})
	}
}

func TestPiCanceledBatchStopsBeforeNextTool(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var executed []string
	err := Run(ctx, Hooks{
		Model: func(context.Context) (Turn, error) {
			return Turn{Calls: []Call{{"a", "first"}, {"b", "second"}}}, nil
		},
		Tool: func(_ context.Context, call Call) (bool, error) {
			executed = append(executed, call.ID)
			cancel()
			return false, nil
		},
	})
	if !errors.Is(err, context.Canceled) || !slices.Equal(executed, []string{"a"}) {
		t.Fatalf("executed=%v err=%v", executed, err)
	}
}

func TestPiCutPoint(t *testing.T) {
	history := []Entry{{"user", 5}, {"assistant", 10}, {"user", 2}, {"assistant", 4}, {"toolResult", 100}}
	for _, tc := range []struct{ keep, first int }{{1, 3}, {104, 3}, {105, 2}, {1000, 0}} {
		got, err := FindCutPoint(history, tc.keep)
		if err != nil || got != tc.first {
			t.Fatalf("keep %d: first=%d want=%d err=%v", tc.keep, got, tc.first, err)
		}
	}
}

package check

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vicolby/june/internal/diag"
)

// TestSettle pins the one decision every entry point makes about a failed run:
// cancellation wins, else a refusal is the verdict of exit 2, else the error is internal.
func TestSettle(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, expire := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer expire()
	internal := errors.New("boom")

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		// wantErr is the error settle must return, nil when the run has a verdict.
		wantErr error
		// wantOut is a substring of the rendered verdict.
		wantOut string
	}{
		{name: "refusal on a live context is a verdict", ctx: context.Background(), err: refusef("no luck. Fix: try again"), wantOut: "no luck. Fix: try again"},
		{name: "wrapped refusal is still a verdict", ctx: context.Background(), err: fmt.Errorf("while testing: %w", refusef("no luck. Fix: try again")), wantOut: "no luck. Fix: try again"},
		{name: "fault refusal keeps its own diagnostics", ctx: context.Background(), err: faultRefusal([]diag.Diagnostic{{Kind: diag.Failure, Sev: diag.Error, File: "rules/a.yml", Code: "A001", Msg: "rules/a.yml: bad. Fix: fix it"}}), wantOut: "rules/a.yml: bad. Fix: fix it"},
		{name: "cancellation wins over a refusal", ctx: cancelled, err: refusef("no luck. Fix: try again"), wantErr: context.Canceled},
		{name: "cancellation wins over a fault refusal", ctx: cancelled, err: faultRefusal([]diag.Diagnostic{{Kind: diag.Failure, Sev: diag.Error, Msg: "bad. Fix: fix it"}}), wantErr: context.Canceled},
		{name: "deadline wins over a refusal", ctx: expired, err: refusef("no luck. Fix: try again"), wantErr: context.DeadlineExceeded},
		{name: "cancellation wins over an internal error", ctx: cancelled, err: internal, wantErr: context.Canceled},
		{name: "internal error on a live context stays an error", ctx: context.Background(), err: internal, wantErr: internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := settle(tt.ctx, Request{Format: diag.Text}, tt.err)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("settle error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if len(got.Out) != 0 || got.Exit != 0 {
					t.Errorf("settle gave a result %+v beside the error %v", got, err)
				}
				return
			}
			if got.Exit != 2 {
				t.Errorf("Exit = %d, want 2", got.Exit)
			}
			if !strings.Contains(string(got.Out), tt.wantOut) {
				t.Errorf("Out = %q, want it to contain %q", got.Out, tt.wantOut)
			}
		})
	}
}

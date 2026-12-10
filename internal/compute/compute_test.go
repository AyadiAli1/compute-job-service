package compute

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	computejobv1 "github.com/AyadiAli1/compute-job-service/gen/go/computejob/v1"
	"github.com/AyadiAli1/compute-job-service/internal/solver"
)

// threeBusSpec is the solver's reference network expressed as protobuf.
func threeBusSpec(delayMs uint32) *computejobv1.JobSpec {
	return &computejobv1.JobSpec{
		Kind: &computejobv1.JobSpec_DcPowerFlow{DcPowerFlow: &computejobv1.DcPowerFlowSpec{
			Buses: []*computejobv1.Bus{
				{Id: 1},
				{Id: 2, InjectionMw: -100},
				{Id: 3, InjectionMw: 50},
			},
			Lines: []*computejobv1.Line{
				{FromBus: 1, ToBus: 2, ReactancePu: 0.1},
				{FromBus: 1, ToBus: 3, ReactancePu: 0.1},
				{FromBus: 2, ToBus: 3, ReactancePu: 0.1},
			},
			SlackBusId: 1,
			BaseMva:    100,
		}},
		SimulatedDelayMs: delayMs,
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	if err := Validate(threeBusSpec(0)); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}

	zeroReactance := threeBusSpec(0)
	zeroReactance.GetDcPowerFlow().Lines[0].ReactancePu = 0

	tests := map[string]*computejobv1.JobSpec{
		"nil spec":        nil,
		"missing kind":    {},
		"delay too long":  threeBusSpec(uint32(MaxSimulatedDelay/time.Millisecond) + 1),
		"invalid network": zeroReactance,
	}
	for name, spec := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := Validate(spec); !errors.Is(err, ErrInvalidSpec) {
				t.Errorf("Validate() error = %v, want ErrInvalidSpec", err)
			}
		})
	}

	// The original solver error must still be detectable.
	if err := Validate(zeroReactance); !errors.Is(err, solver.ErrInvalidNetwork) {
		t.Errorf("error = %v, want it to wrap solver.ErrInvalidNetwork", err)
	}
}

func TestExecuteThreeBus(t *testing.T) {
	t.Parallel()

	res, err := Execute(t.Context(), threeBusSpec(0))
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	dc := res.GetDcPowerFlow()

	if got := dc.GetBusAnglesRad()[2]; math.Abs(got-(-0.05)) > 1e-9 {
		t.Errorf("angle bus 2 = %g, want -0.05", got)
	}
	if got := dc.GetLineFlows()[0].GetFlowMw(); math.Abs(got-50) > 1e-9 {
		t.Errorf("flow 1->2 = %g, want 50", got)
	}
	if got := dc.GetSlackInjectionMw(); math.Abs(got-50) > 1e-9 {
		t.Errorf("slack injection = %g, want 50", got)
	}
}

func TestExecuteCancelledDuringDelay(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	start := time.Now()
	_, err := Execute(ctx, threeBusSpec(10_000)) // 10 s delay
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Execute took %s, expected it to return immediately", elapsed)
	}
}

func TestExecuteMissingKind(t *testing.T) {
	t.Parallel()

	if _, err := Execute(t.Context(), &computejobv1.JobSpec{}); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("error = %v, want ErrInvalidSpec", err)
	}
}

func TestExecuteDisconnectedNetwork(t *testing.T) {
	t.Parallel()

	spec := threeBusSpec(0)
	spec.GetDcPowerFlow().Lines = spec.GetDcPowerFlow().Lines[:1] // only line 1-2: bus 3 isolated
	if _, err := Execute(t.Context(), spec); !errors.Is(err, solver.ErrSingularMatrix) {
		t.Errorf("error = %v, want solver.ErrSingularMatrix", err)
	}
}

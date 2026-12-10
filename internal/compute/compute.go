// Package compute connects protobuf job specs with the solver package.
package compute

import (
	"context"
	"errors"
	"fmt"
	"time"

	computejobv1 "github.com/AyadiAli1/compute-job-service/gen/go/computejob/v1"
	"github.com/AyadiAli1/compute-job-service/internal/solver"
)

// ErrInvalidSpec is wrapped by all validation errors.
var ErrInvalidSpec = errors.New("invalid job spec")

// MaxSimulatedDelay limits the artificial delay a client may request.
const MaxSimulatedDelay = time.Minute

// Validate checks a job spec before it is accepted. All returned errors
// wrap ErrInvalidSpec.
func Validate(spec *computejobv1.JobSpec) error {
	dc := spec.GetDcPowerFlow() // getters are nil-safe in generated code
	if dc == nil {
		return fmt.Errorf("%w: job kind is missing or unsupported", ErrInvalidSpec)
	}
	if d := simulatedDelay(spec); d > MaxSimulatedDelay {
		return fmt.Errorf("%w: simulated delay %s exceeds maximum %s", ErrInvalidSpec, d, MaxSimulatedDelay)
	}
	if err := networkFromProto(dc).Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSpec, err)
	}
	return nil
}

// Execute runs a job: it waits for the optional simulated delay and then
// solves the DC power flow. It returns ctx.Err() if ctx is cancelled.
func Execute(ctx context.Context, spec *computejobv1.JobSpec) (*computejobv1.JobResult, error) {
	if d := simulatedDelay(spec); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}

	dc := spec.GetDcPowerFlow()
	if dc == nil {
		return nil, fmt.Errorf("%w: job kind is missing or unsupported", ErrInvalidSpec)
	}
	res, err := solver.SolveDCPowerFlow(ctx, networkFromProto(dc))
	if err != nil {
		return nil, err
	}
	return &computejobv1.JobResult{
		Kind: &computejobv1.JobResult_DcPowerFlow{DcPowerFlow: resultToProto(res)},
	}, nil
}

func simulatedDelay(spec *computejobv1.JobSpec) time.Duration {
	return time.Duration(spec.GetSimulatedDelayMs()) * time.Millisecond
}

func networkFromProto(p *computejobv1.DcPowerFlowSpec) solver.Network {
	n := solver.Network{
		SlackBusID: p.GetSlackBusId(),
		BaseMVA:    p.GetBaseMva(),
		Buses:      make([]solver.Bus, 0, len(p.GetBuses())),
		Lines:      make([]solver.Line, 0, len(p.GetLines())),
	}
	for _, b := range p.GetBuses() {
		n.Buses = append(n.Buses, solver.Bus{ID: b.GetId(), InjectionMW: b.GetInjectionMw()})
	}
	for _, l := range p.GetLines() {
		n.Lines = append(n.Lines, solver.Line{
			From:        l.GetFromBus(),
			To:          l.GetToBus(),
			ReactancePU: l.GetReactancePu(),
		})
	}
	return n
}

func resultToProto(r solver.Result) *computejobv1.DcPowerFlowResult {
	out := &computejobv1.DcPowerFlowResult{
		BusAnglesRad:     r.BusAnglesRad,
		SlackInjectionMw: r.SlackInjectionMW,
		LineFlows:        make([]*computejobv1.LineFlow, 0, len(r.LineFlows)),
	}
	for _, f := range r.LineFlows {
		out.LineFlows = append(out.LineFlows, &computejobv1.LineFlow{
			FromBus: f.From,
			ToBus:   f.To,
			FlowMw:  f.FlowMW,
		})
	}
	return out
}

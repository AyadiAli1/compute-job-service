package solver

import (
	"context"
	"errors"
	"math"
	"testing"
)

const tolerance = 1e-9

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < tolerance
}

// threeBusNetwork returns the meshed reference network that can be
// verified by hand (see PR description). Each call returns fresh slices,
// so tests may modify the result.
func threeBusNetwork() Network {
	return Network{
		Buses: []Bus{
			{ID: 1},
			{ID: 2, InjectionMW: -100},
			{ID: 3, InjectionMW: 50},
		},
		Lines: []Line{
			{From: 1, To: 2, ReactancePU: 0.1},
			{From: 1, To: 3, ReactancePU: 0.1},
			{From: 2, To: 3, ReactancePU: 0.1},
		},
		SlackBusID: 1,
		BaseMVA:    100,
	}
}

func TestSolveDCPowerFlowThreeBus(t *testing.T) {
	t.Parallel()

	res, err := SolveDCPowerFlow(t.Context(), threeBusNetwork())
	if err != nil {
		t.Fatalf("SolveDCPowerFlow() error = %v", err)
	}

	for id, want := range map[uint32]float64{1: 0, 2: -0.05, 3: 0} {
		if got := res.BusAnglesRad[id]; !approxEqual(got, want) {
			t.Errorf("angle[bus %d] = %g, want %g", id, got, want)
		}
	}

	wantFlows := []float64{50, 0, -50}
	if len(res.LineFlows) != len(wantFlows) {
		t.Fatalf("got %d line flows, want %d", len(res.LineFlows), len(wantFlows))
	}
	for i, want := range wantFlows {
		f := res.LineFlows[i]
		if !approxEqual(f.FlowMW, want) {
			t.Errorf("flow %d->%d = %g MW, want %g MW", f.From, f.To, f.FlowMW, want)
		}
	}

	if !approxEqual(res.SlackInjectionMW, 50) {
		t.Errorf("slack injection = %g MW, want 50 MW", res.SlackInjectionMW)
	}
}

// TestSolveDCPowerFlowPowerBalance checks Kirchhoff's current law: at
// every bus, the injection equals the sum of flows leaving the bus.
func TestSolveDCPowerFlowPowerBalance(t *testing.T) {
	t.Parallel()

	n := threeBusNetwork()
	res, err := SolveDCPowerFlow(t.Context(), n)
	if err != nil {
		t.Fatalf("SolveDCPowerFlow() error = %v", err)
	}

	outflow := make(map[uint32]float64)
	for _, f := range res.LineFlows {
		outflow[f.From] += f.FlowMW
		outflow[f.To] -= f.FlowMW
	}

	for _, bus := range n.Buses {
		injection := bus.InjectionMW
		if bus.ID == n.SlackBusID {
			injection = res.SlackInjectionMW
		}
		if !approxEqual(outflow[bus.ID], injection) {
			t.Errorf("bus %d: outflow %g MW != injection %g MW", bus.ID, outflow[bus.ID], injection)
		}
	}
}

func TestSolveDCPowerFlowTwoBus(t *testing.T) {
	t.Parallel()

	for _, base := range []float64{100, 0} { // 0 falls back to 100 MVA
		n := Network{
			Buses:      []Bus{{ID: 1}, {ID: 2, InjectionMW: -80}},
			Lines:      []Line{{From: 1, To: 2, ReactancePU: 0.2}},
			SlackBusID: 1,
			BaseMVA:    base,
		}
		res, err := SolveDCPowerFlow(t.Context(), n)
		if err != nil {
			t.Fatalf("base %g: error = %v", base, err)
		}
		if got := res.BusAnglesRad[2]; !approxEqual(got, -0.16) {
			t.Errorf("base %g: angle = %g, want -0.16", base, got)
		}
		if got := res.LineFlows[0].FlowMW; !approxEqual(got, 80) {
			t.Errorf("base %g: flow = %g, want 80", base, got)
		}
	}
}

func TestSolveDCPowerFlowDisconnected(t *testing.T) {
	t.Parallel()

	n := Network{
		Buses:      []Bus{{ID: 1}, {ID: 2, InjectionMW: -10}, {ID: 3, InjectionMW: -5}},
		Lines:      []Line{{From: 1, To: 2, ReactancePU: 0.1}}, // bus 3 is isolated
		SlackBusID: 1,
	}
	if _, err := SolveDCPowerFlow(t.Context(), n); !errors.Is(err, ErrSingularMatrix) {
		t.Errorf("error = %v, want ErrSingularMatrix", err)
	}
}

func TestSolveDCPowerFlowCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel() // cancel before solving

	if _, err := SolveDCPowerFlow(ctx, threeBusNetwork()); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

func TestSolveDCPowerFlowRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	n := threeBusNetwork()
	n.Lines[0].ReactancePU = 0
	if _, err := SolveDCPowerFlow(t.Context(), n); !errors.Is(err, ErrInvalidNetwork) {
		t.Errorf("error = %v, want ErrInvalidNetwork", err)
	}
}

func TestNetworkValidate(t *testing.T) {
	t.Parallel()

	if err := threeBusNetwork().Validate(); err != nil {
		t.Fatalf("valid network rejected: %v", err)
	}

	// Each case breaks exactly one rule of an otherwise valid network.
	tests := map[string]func(n *Network){
		"too few buses":       func(n *Network) { n.Buses = n.Buses[:1] },
		"no lines":            func(n *Network) { n.Lines = nil },
		"negative base MVA":   func(n *Network) { n.BaseMVA = -1 },
		"duplicate bus id":    func(n *Network) { n.Buses[2].ID = 2 },
		"infinite injection":  func(n *Network) { n.Buses[1].InjectionMW = math.Inf(1) },
		"unknown slack bus":   func(n *Network) { n.SlackBusID = 99 },
		"self loop":           func(n *Network) { n.Lines[0].To = n.Lines[0].From },
		"line to unknown bus": func(n *Network) { n.Lines[0].To = 99 },
		"zero reactance":      func(n *Network) { n.Lines[0].ReactancePU = 0 },
		"negative reactance":  func(n *Network) { n.Lines[0].ReactancePU = -0.1 },
		"NaN reactance":       func(n *Network) { n.Lines[0].ReactancePU = math.NaN() },
	}

	for name, breakRule := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := threeBusNetwork()
			breakRule(&n)
			if err := n.Validate(); !errors.Is(err, ErrInvalidNetwork) {
				t.Errorf("Validate() error = %v, want ErrInvalidNetwork", err)
			}
		})
	}
}

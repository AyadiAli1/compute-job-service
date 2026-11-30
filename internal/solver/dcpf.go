// Package solver implements a DC power flow calculation.
// It has no dependency on gRPC or protobuf.
package solver

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// ErrInvalidNetwork is returned when the input network is malformed.
var ErrInvalidNetwork = errors.New("invalid network")

// defaultBaseMVA is used when Network.BaseMVA is zero.
const defaultBaseMVA = 100.0

// Bus is a network node with a net active power injection in MW
// (generation minus load). The injection of the slack bus is ignored.
type Bus struct {
	ID          uint32
	InjectionMW float64
}

// Line connects two buses with a series reactance in per unit.
type Line struct {
	From, To    uint32
	ReactancePU float64
}

// Network is the input of a DC power flow.
type Network struct {
	Buses      []Bus
	Lines      []Line
	SlackBusID uint32
	BaseMVA    float64 // 0 means defaultBaseMVA
}

// LineFlow is the active power flow on a line; positive values flow
// from From to To.
type LineFlow struct {
	From, To uint32
	FlowMW   float64
}

// Result is the solution of a DC power flow.
type Result struct {
	BusAnglesRad     map[uint32]float64
	LineFlows        []LineFlow // same order as Network.Lines
	SlackInjectionMW float64
}

// Validate checks the network for structural errors. All returned errors
// wrap ErrInvalidNetwork.
func (n Network) Validate() error {
	if len(n.Buses) < 2 {
		return invalidf("at least two buses are required, got %d", len(n.Buses))
	}
	if len(n.Lines) == 0 {
		return invalidf("at least one line is required")
	}
	if n.BaseMVA < 0 || !isFinite(n.BaseMVA) {
		return invalidf("base MVA must be a non-negative number, got %g", n.BaseMVA)
	}

	// A map with empty struct values is Go's idiomatic "set".
	ids := make(map[uint32]struct{}, len(n.Buses))
	for _, bus := range n.Buses {
		if _, exists := ids[bus.ID]; exists {
			return invalidf("duplicate bus id %d", bus.ID)
		}
		if !isFinite(bus.InjectionMW) {
			return invalidf("bus %d: injection must be finite", bus.ID)
		}
		ids[bus.ID] = struct{}{}
	}
	if _, ok := ids[n.SlackBusID]; !ok {
		return invalidf("slack bus %d does not exist", n.SlackBusID)
	}

	for i, line := range n.Lines {
		if line.From == line.To {
			return invalidf("line %d connects bus %d to itself", i, line.From)
		}
		for _, id := range []uint32{line.From, line.To} {
			if _, ok := ids[id]; !ok {
				return invalidf("line %d references unknown bus %d", i, id)
			}
		}
		if !isFinite(line.ReactancePU) || line.ReactancePU <= 0 {
			return invalidf("line %d: reactance must be > 0, got %g", i, line.ReactancePU)
		}
	}
	return nil
}

// SolveDCPowerFlow validates the network and computes bus angles,
// line flows and the slack injection.
func SolveDCPowerFlow(ctx context.Context, n Network) (Result, error) {
	if err := n.Validate(); err != nil {
		return Result{}, err
	}
	base := n.BaseMVA
	if base == 0 {
		base = defaultBaseMVA
	}

	// Assign matrix indices 0..m-1 to all non-slack buses.
	index := make(map[uint32]int, len(n.Buses)-1)
	for _, bus := range n.Buses {
		if bus.ID != n.SlackBusID {
			index[bus.ID] = len(index)
		}
	}
	m := len(index)

	// Build the reduced susceptance matrix B' and injection vector P'
	// (slack row and column removed, injections in per unit).
	bMatrix := make([][]float64, m)
	for i := range bMatrix {
		bMatrix[i] = make([]float64, m)
	}
	p := make([]float64, m)
	for _, bus := range n.Buses {
		if i, ok := index[bus.ID]; ok {
			p[i] = bus.InjectionMW / base
		}
	}
	for _, line := range n.Lines {
		y := 1 / line.ReactancePU
		i, fromInMatrix := index[line.From]
		j, toInMatrix := index[line.To]
		if fromInMatrix {
			bMatrix[i][i] += y
		}
		if toInMatrix {
			bMatrix[j][j] += y
		}
		if fromInMatrix && toInMatrix {
			bMatrix[i][j] -= y
			bMatrix[j][i] -= y
		}
	}

	theta, err := solveLinear(ctx, bMatrix, p)
	if err != nil {
		if errors.Is(err, ErrSingularMatrix) {
			return Result{}, fmt.Errorf("network is not connected: %w", err)
		}
		return Result{}, err // e.g. context.Canceled
	}

	angles := make(map[uint32]float64, len(n.Buses))
	angles[n.SlackBusID] = 0
	for id, i := range index {
		angles[id] = theta[i]
	}

	flows := make([]LineFlow, 0, len(n.Lines))
	for _, line := range n.Lines {
		flow := (angles[line.From] - angles[line.To]) / line.ReactancePU * base
		flows = append(flows, LineFlow{From: line.From, To: line.To, FlowMW: flow})
	}

	// Lossless model: the slack bus balances all other injections.
	var slack float64
	for _, bus := range n.Buses {
		if bus.ID != n.SlackBusID {
			slack -= bus.InjectionMW
		}
	}

	return Result{BusAnglesRad: angles, LineFlows: flows, SlackInjectionMW: slack}, nil
}

// invalidf returns an error wrapping ErrInvalidNetwork.
func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidNetwork, fmt.Sprintf(format, args...))
}

func isFinite(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

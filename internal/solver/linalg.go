package solver

import (
	"context"
	"errors"
	"math"
)

// ErrSingularMatrix is returned when a linear system has no unique solution.
// For a DC power flow this means the network is not connected.
var ErrSingularMatrix = errors.New("singular matrix")

// pivotEpsilon is the threshold below which a pivot is treated as zero.
const pivotEpsilon = 1e-12

// solveLinear solves a·x = b using Gaussian elimination with partial
// pivoting. It modifies a and b in place. The context is checked once per
// column so that long-running solves can be cancelled.
func solveLinear(ctx context.Context, a [][]float64, b []float64) ([]float64, error) {
	n := len(b)

	// Forward elimination: transform a into an upper triangular matrix.
	for col := 0; col < n; col++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		// Partial pivoting: move the row with the largest absolute value
		// in this column to the top. Avoids division by (almost) zero.
		pivot := col
		for row := col + 1; row < n; row++ {
			if math.Abs(a[row][col]) > math.Abs(a[pivot][col]) {
				pivot = row
			}
		}
		if math.Abs(a[pivot][col]) < pivotEpsilon {
			return nil, ErrSingularMatrix
		}
		a[col], a[pivot] = a[pivot], a[col]
		b[col], b[pivot] = b[pivot], b[col]

		// Eliminate the entries below the pivot.
		for row := col + 1; row < n; row++ {
			factor := a[row][col] / a[col][col]
			for k := col; k < n; k++ {
				a[row][k] -= factor * a[col][k]
			}
			b[row] -= factor * b[col]
		}
	}

	// Back substitution: solve from the last row upwards.
	x := make([]float64, n)
	for row := n - 1; row >= 0; row-- {
		sum := b[row]
		for k := row + 1; k < n; k++ {
			sum -= a[row][k] * x[k]
		}
		x[row] = sum / a[row][row]
	}
	return x, nil
}

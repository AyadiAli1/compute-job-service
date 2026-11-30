package solver

import (
	"errors"
	"testing"
)

func TestSolveLinear(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		a       [][]float64
		b, want []float64
	}{
		{
			name: "identity",
			a:    [][]float64{{1, 0}, {0, 1}},
			b:    []float64{3, 4},
			want: []float64{3, 4},
		},
		{
			// Without pivoting this would divide by a[0][0] = 0.
			name: "requires pivoting",
			a:    [][]float64{{0, 1}, {1, 0}},
			b:    []float64{2, 3},
			want: []float64{3, 2},
		},
		{
			name: "3x3 textbook example",
			a:    [][]float64{{2, 1, -1}, {-3, -1, 2}, {-2, 1, 2}},
			b:    []float64{8, -11, -3},
			want: []float64{2, 3, -1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := solveLinear(t.Context(), tt.a, tt.b)
			if err != nil {
				t.Fatalf("solveLinear() error = %v", err)
			}
			for i := range tt.want {
				if !approxEqual(got[i], tt.want[i]) {
					t.Errorf("x[%d] = %g, want %g", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestSolveLinearSingular(t *testing.T) {
	t.Parallel()

	a := [][]float64{{1, 2}, {2, 4}} // second row = 2 × first row
	if _, err := solveLinear(t.Context(), a, []float64{1, 2}); !errors.Is(err, ErrSingularMatrix) {
		t.Errorf("error = %v, want ErrSingularMatrix", err)
	}
}

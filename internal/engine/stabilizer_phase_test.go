package engine

import (
	"math/cmplx"
	"testing"
)

// Independent explicit matrices test every commuting two-qubit Pauli product,
// including local Y factors and both input signs (Aaronson-Gottesman tableau).
func TestTableauRowsumIncludesYPhases(t *testing.T) {
	matrices := [4][2][2]complex128{{{1, 0}, {0, 1}}, {{0, 1}, {1, 0}}, {{0, -1i}, {1i, 0}}, {{1, 0}, {0, -1}}}
	matrix := func(a, b, sign int) [4][4]complex128 {
		var m [4][4]complex128
		factor := complex(float64(1-2*sign), 0)
		for r := 0; r < 4; r++ {
			for c := 0; c < 4; c++ {
				m[r][c] = factor * matrices[a][r&1][c&1] * matrices[b][r>>1][c>>1]
			}
		}
		return m
	}
	for a := 0; a < 16; a++ {
		for b := 0; b < 16; b++ {
			for sa := 0; sa < 2; sa++ {
				for sb := 0; sb < 2; sb++ {
					left, right := matrix(a%4, a/4, sa), matrix(b%4, b/4, sb)
					var product, reverse [4][4]complex128
					commutes := true
					for r := 0; r < 4; r++ {
						for c := 0; c < 4; c++ {
							for k := 0; k < 4; k++ {
								product[r][c] += left[r][k] * right[k][c]
								reverse[r][c] += right[r][k] * left[k][c]
							}
							commutes = commutes && product[r][c] == reverse[r][c]
						}
					}
					if !commutes {
						continue
					}
					tableau := NewTableau(2)
					set := func(row, p, sign int) {
						tableau.r[row] = byte(sign)
						for q := 0; q < 2; q++ {
							v := p & 3
							p >>= 2
							tableau.x[row][q] = 0
							tableau.z[row][q] = 0
							if v == 1 || v == 2 {
								tableau.x[row][q] = 1
							}
							if v == 2 || v == 3 {
								tableau.z[row][q] = 1
							}
						}
					}
					set(0, b, sb)
					set(1, a, sa)
					tableau.rowsum(0, 1)
					axes := [2]int{}
					for q := 0; q < 2; q++ {
						x, z := tableau.x[0][q], tableau.z[0][q]
						if x == 1 && z == 1 {
							axes[q] = 2
						} else if x == 1 {
							axes[q] = 1
						} else if z == 1 {
							axes[q] = 3
						}
					}
					actual := matrix(axes[0], axes[1], int(tableau.r[0]))
					for r := 0; r < 4; r++ {
						for c := 0; c < 4; c++ {
							if cmplx.Abs(product[r][c]-actual[r][c]) > 1e-12 {
								t.Fatalf("Paulis %d,%d signs %d,%d at %d,%d: %v != %v", a, b, sa, sb, r, c, actual[r][c], product[r][c])
							}
						}
					}
				}
			}
		}
	}
}

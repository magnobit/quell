// Copyright 2026 Magnobit, Inc. All rights reserved.

package mps

import (
	"math"
	"math/cmplx"
	"runtime"
	"sort"
	"sync"
)

// svd computes A = U diag(S) V^dagger for a row-major m x n complex matrix.
// U is m x k, S has k entries in descending order, Vh is k x n, with
// k = min(m, n).
//
// Method: Householder QR (A = QR), then one-sided Jacobi on R^dagger
// (Drmač-Veselić preconditioning, which needs far fewer sweeps than Jacobi
// on A), with disjoint rotation pairs run in parallel. Jacobi keeps full
// relative accuracy for small singular values, which truncation relies on.
func svd(a []complex128, m, n int) (u []complex128, s []float64, vh []complex128) {
	if m < n {
		// Factor A^dagger = U' S V'^dagger, then A = V' S U'^dagger.
		at := make([]complex128, n*m)
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				at[j*m+i] = cmplx.Conj(a[i*n+j])
			}
		}
		u2, s2, vh2 := svd(at, n, m)
		k := len(s2)
		u = make([]complex128, m*k)
		for i := 0; i < k; i++ {
			for j := 0; j < m; j++ {
				u[j*k+i] = cmplx.Conj(vh2[i*m+j])
			}
		}
		vh = make([]complex128, k*n)
		for i := 0; i < n; i++ {
			for j := 0; j < k; j++ {
				vh[j*n+i] = cmplx.Conj(u2[i*k+j])
			}
		}
		return u, s2, vh
	}
	// Column-major copy of A.
	cols := make([][]complex128, n)
	for j := range cols {
		cols[j] = make([]complex128, m)
		for i := 0; i < m; i++ {
			cols[j][i] = a[i*n+j]
		}
	}
	// A P = Q R by column-pivoted Householder QR, reflectors stored apart.
	refl, tau, perm := householderQR(cols, m, n)
	// X = R^dagger (n x n), column j of X = conj(row j of R).
	x := make([][]complex128, n)
	for j := 0; j < n; j++ {
		x[j] = make([]complex128, n)
		for i := j; i < n; i++ { // R[j][i] = cols[i][j] for i >= j
			x[j][i] = cmplx.Conj(cols[i][j])
		}
	}
	v := make([][]complex128, n)
	for j := range v {
		v[j] = make([]complex128, n)
		v[j][j] = 1
	}
	norm2 := jacobi(x, v)
	// X V = W = U_x Sigma, so R = V Sigma U_x^dagger and A = (Q V) Sigma U_x^dagger.
	order := make([]int, n)
	for j := range order {
		order[j] = j
	}
	sort.SliceStable(order, func(i, j int) bool { return norm2[order[i]] > norm2[order[j]] })
	k := n
	s = make([]float64, k)
	vh = make([]complex128, k*n)
	qv := make([][]complex128, k) // columns of Q V, permuted
	for col, j := range order {
		sigma := math.Sqrt(norm2[j])
		s[col] = sigma
		if sigma > 0 {
			inv := 1 / sigma
			for i := 0; i < n; i++ {
				// row col of Vh = (U_x column j)^dagger
				vh[col*n+perm[i]] = cmplx.Conj(x[j][i]) * complex(inv, 0)
			}
		}
		c := make([]complex128, m)
		copy(c, v[j])
		qv[col] = c
	}
	applyQ(refl, tau, qv, m)
	u = make([]complex128, m*k)
	for col := 0; col < k; col++ {
		for i := 0; i < m; i++ {
			u[i*k+col] = qv[col][i]
		}
	}
	completeZeroRows(vh, k, n, s)
	return u, s, vh
}

// householderQR factors the m x n column-major matrix in place with column
// pivoting (A P = Q R): on return cols holds R (columns in pivoted order),
// refl[k] is the k-th reflector (I - tau v v^H), and column i of R came
// from column perm[i] of A.
func householderQR(cols [][]complex128, m, n int) ([][]complex128, []float64, []int) {
	refl := make([][]complex128, n)
	tau := make([]float64, n)
	perm := make([]int, n)
	rest := make([]float64, n) // squared norm of rows k.. of each column
	for j := range perm {
		perm[j] = j
		rest[j] = sqnorm(cols[j])
	}
	for k := 0; k < n && k < m; k++ {
		best := k
		for j := k + 1; j < n; j++ {
			if rest[j] > rest[best] {
				best = j
			}
		}
		cols[k], cols[best] = cols[best], cols[k]
		perm[k], perm[best] = perm[best], perm[k]
		rest[k], rest[best] = rest[best], rest[k]
		x := cols[k][k:]
		nrm := math.Sqrt(sqnorm(x))
		if nrm == 0 {
			continue
		}
		ph := complex(1, 0)
		if x[0] != 0 {
			ph = x[0] / complex(cmplx.Abs(x[0]), 0)
		}
		alpha := -ph * complex(nrm, 0)
		vk := make([]complex128, len(x))
		copy(vk, x)
		vk[0] -= alpha
		vv := sqnorm(vk)
		if vv == 0 {
			continue
		}
		refl[k], tau[k] = vk, 2/vv
		x[0] = alpha
		for i := 1; i < len(x); i++ {
			x[i] = 0
		}
		parallelCols(k+1, n, m*(n-k), func(j int) {
			reflect(vk, tau[k], cols[j][k:])
		})
		for j := k + 1; j < n; j++ {
			r := cols[j][k]
			rest[j] -= real(r)*real(r) + imag(r)*imag(r)
			if rest[j] < 1e-12*sqnorm(cols[j]) { // recompute when cancellation bites
				rest[j] = sqnorm(cols[j][k+1:])
			}
		}
	}
	return refl, tau, perm
}

// reflect applies (I - tau v v^H) to y in place.
func reflect(v []complex128, tau float64, y []complex128) {
	var d complex128
	for i, vi := range v {
		d += cmplx.Conj(vi) * y[i]
	}
	if d == 0 {
		return
	}
	d *= complex(tau, 0)
	for i, vi := range v {
		y[i] -= d * vi
	}
}

// applyQ replaces each length-m column c (whose first n entries are set and
// the rest zero) by Q c, with Q = H_0 H_1 ... H_{n-1}.
func applyQ(refl [][]complex128, tau []float64, cs [][]complex128, m int) {
	parallelCols(0, len(cs), m*len(refl), func(j int) {
		for k := len(refl) - 1; k >= 0; k-- {
			if refl[k] != nil {
				reflect(refl[k], tau[k], cs[j][k:])
			}
		}
	})
}

// jacobi orthogonalises the columns of w by one-sided Jacobi rotations,
// accumulating the same rotations into v. It returns the squared column norms.
func jacobi(w, v [][]complex128) []float64 {
	n := len(w)
	norm2 := make([]float64, n)
	for j := range w {
		norm2[j] = sqnorm(w[j])
	}
	if n < 2 {
		return norm2
	}
	// Round-robin tournament: n-1 (or n) rounds of disjoint pairs per sweep.
	players := n
	if players%2 == 1 {
		players++
	}
	ring := make([]int, players)
	for i := range ring {
		ring[i] = i
	}
	const eps = 1e-15
	m := len(w[0])
	work := m * n
	for sweep := 0; sweep < 60; sweep++ {
		var rotated int64
		var mu sync.Mutex
		for round := 0; round < players-1; round++ {
			pairs := make([][2]int, 0, players/2)
			for i := 0; i < players/2; i++ {
				p, q := ring[i], ring[players-1-i]
				if p >= n || q >= n {
					continue
				}
				if p > q {
					p, q = q, p
				}
				pairs = append(pairs, [2]int{p, q})
			}
			parallelCols(0, len(pairs), work, func(t int) {
				p, q := pairs[t][0], pairs[t][1]
				if rotate(w[p], w[q], v[p], v[q], &norm2[p], &norm2[q], eps) {
					mu.Lock()
					rotated++
					mu.Unlock()
				}
			})
			// Rotate every position except the first.
			last := ring[players-1]
			copy(ring[2:], ring[1:players-1])
			ring[1] = last
		}
		// Refresh norms once per sweep to stop drift from the cheap updates.
		for j := range w {
			norm2[j] = sqnorm(w[j])
		}
		if rotated == 0 {
			break
		}
	}
	return norm2
}

// rotate orthogonalises columns wp, wq (and applies the same rotation to vp,
// vq). It reports whether a rotation was applied.
func rotate(wp, wq, vp, vq []complex128, np, nq *float64, eps float64) bool {
	alpha, beta := *np, *nq
	if alpha == 0 || beta == 0 {
		return false
	}
	var gr, gi float64
	for i := range wp {
		ar, ai := real(wp[i]), imag(wp[i])
		br, bi := real(wq[i]), imag(wq[i])
		gr += ar*br + ai*bi
		gi += ar*bi - ai*br
	}
	g := complex(gr, gi)
	ag := math.Hypot(gr, gi)
	if ag <= eps*math.Sqrt(alpha*beta) {
		return false
	}
	pr, pi := real(g)/ag, -imag(g)/ag // conj(g)/|g|
	zeta := (beta - alpha) / (2 * ag)
	t := 1 / (math.Abs(zeta) + math.Sqrt(1+zeta*zeta))
	if zeta < 0 {
		t = -t
	}
	c := 1 / math.Sqrt(1+t*t)
	sn := c * t
	rot := func(a, b []complex128) {
		for i := range a {
			xr, xi := real(a[i]), imag(a[i])
			br, bi := real(b[i]), imag(b[i])
			yr, yi := br*pr-bi*pi, br*pi+bi*pr // b * conj(g)/|g|
			a[i] = complex(c*xr-sn*yr, c*xi-sn*yi)
			b[i] = complex(sn*xr+c*yr, sn*xi+c*yi)
		}
	}
	rot(wp, wq)
	rot(vp, vq)
	*np, *nq = alpha-t*ag, beta+t*ag
	if *np < 0 {
		*np = sqnorm(wp)
	}
	return true
}

// parallelCols runs f(j) for j in [from, to), across goroutines when the
// total work is large enough to pay for them.
func parallelCols(from, to, work int, f func(j int)) {
	count := to - from
	workers := runtime.GOMAXPROCS(0)
	if count < 2 || workers < 2 || work < 1<<15 {
		for j := from; j < to; j++ {
			f(j)
		}
		return
	}
	if workers > count {
		workers = count
	}
	var wg sync.WaitGroup
	chunk := (count + workers - 1) / workers
	for start := from; start < to; start += chunk {
		end := start + chunk
		if end > to {
			end = to
		}
		wg.Add(1)
		go func(start, end int) {
			defer wg.Done()
			for j := start; j < end; j++ {
				f(j)
			}
		}(start, end)
	}
	wg.Wait()
}

// completeZeroRows gives zero singular values orthonormal right vectors, so
// Vh keeps orthonormal rows (needed when a truncated bond keeps them).
func completeZeroRows(vh []complex128, k, n int, s []float64) {
	for row := 0; row < k; row++ {
		if s[row] > 0 {
			continue
		}
		for e := 0; e < n; e++ {
			vec := make([]complex128, n)
			vec[e] = 1
			for r := 0; r < k; r++ {
				if r == row || (s[r] == 0 && r > row) {
					continue
				}
				var d complex128
				for i := 0; i < n; i++ {
					d += vh[r*n+i] * vec[i]
				}
				for i := 0; i < n; i++ {
					vec[i] -= d * cmplx.Conj(vh[r*n+i])
				}
			}
			if nrm := math.Sqrt(sqnorm(vec)); nrm > 1e-8 {
				for i := 0; i < n; i++ {
					vh[row*n+i] = cmplx.Conj(vec[i]) / complex(nrm, 0)
				}
				break
			}
		}
	}
}

// qrThin factors a row-major m x n matrix as A = Q R with Q m x k having
// orthonormal columns and R k x n, k = min(m, n). (Pivoted internally; R is
// returned with its columns back in the original order.)
func qrThin(a []complex128, m, n int) (q []complex128, r []complex128, k int) {
	if m < n {
		k = m
	} else {
		k = n
	}
	cols := make([][]complex128, n)
	for j := range cols {
		cols[j] = make([]complex128, m)
		for i := 0; i < m; i++ {
			cols[j][i] = a[i*n+j]
		}
	}
	refl, tau, perm := householderQR(cols, m, n)
	r = make([]complex128, k*n)
	for j := 0; j < n; j++ {
		for i := 0; i < k && i <= j; i++ {
			r[i*n+perm[j]] = cols[j][i]
		}
	}
	qc := make([][]complex128, k)
	for j := range qc {
		qc[j] = make([]complex128, m)
		qc[j][j] = 1
	}
	if len(refl) > k {
		refl, tau = refl[:k], tau[:k]
	}
	applyQ(refl, tau, qc, m)
	q = make([]complex128, m*k)
	for j := 0; j < k; j++ {
		for i := 0; i < m; i++ {
			q[i*k+j] = qc[j][i]
		}
	}
	return q, r, k
}

func sqnorm(x []complex128) float64 {
	s := 0.0
	for _, v := range x {
		s += real(v)*real(v) + imag(v)*imag(v)
	}
	return s
}

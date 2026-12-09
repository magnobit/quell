// Copyright 2026 Magnobit, Inc. All rights reserved.

package qec

// quell-qec-certificate-v1: an additive sidecar that bounds logical failure
// from an ordered, complete record of executions. It uses established
// statistics only (RareFault R1 specification) and never modifies
// quell-qec-assurance-v1 artifacts, which it may reference by checksum.

import (
	"errors"
	"fmt"
	"math"
)

const (
	ShotRecordSchema  = "quell-qec-shot-record-v1"
	CertificateSchema = "quell-qec-certificate-v1"
)

// Claims a certificate can make.
const (
	ClaimHistoricalAverage = "HISTORICAL_AVERAGE_UPPER"
	ClaimIIDRate           = "IID_RATE_UPPER"
	ClaimThreshold         = "THRESHOLD_DECISION"
)

// Claims that are always refused, with their reason codes.
var refusedClaims = map[string][2]string{
	"LONG_RUN_RATE":            {"UNSUPPORTED_LONG_RUN", "outcome counts cannot certify a long-run device rate without burst-process assumptions"},
	"NEXT_EXECUTION":           {"UNSUPPORTED_FUTURE", "past counts do not constrain the next execution or a future window: a burst can start at any time"},
	"FUTURE_WINDOW":            {"UNSUPPORTED_FUTURE", "past counts do not constrain the next execution or a future window: a burst can start at any time"},
	"PER_SHOT":                 {"UNSUPPORTED_PER_SHOT", "the bound is an average, not a statement about any single execution or the worst case"},
	"WORST_CASE":               {"UNSUPPORTED_PER_SHOT", "the bound is an average, not a statement about any single execution or the worst case"},
	"ACCREDITATION":            {"NOT_IMPLEMENTED", "only a statistical bound is available; trap-based accreditation protocols are not implemented"},
	"HARDWARE_FAULT_TOLERANCE": {"NOT_ESTABLISHED", "no device execution is involved; hardware fault tolerance is not established"},
}

// RecordedShot is one recorded execution.
type RecordedShot struct {
	Index     int    `json:"index"`
	Outcome   string `json:"outcome"` // fail, ok, unknown
	Time      string `json:"time,omitempty"`
	Detectors []int  `json:"detectors,omitempty"`
}

// ShotRecord is an ordered, complete list of executions.
type ShotRecord struct {
	Schema     string         `json:"schema"`
	Provenance string         `json:"provenance"` // quell-simulation or imported
	Count      int            `json:"count"`
	RecordHash string         `json:"record_hash"`
	Shots      []RecordedShot `json:"shots"`
}

// NewShotRecord builds a record from ordered outcomes (true = logical failure).
func NewShotRecord(failures []bool, provenance string) (*ShotRecord, error) {
	r := &ShotRecord{Schema: ShotRecordSchema, Provenance: provenance, Count: len(failures)}
	r.Shots = make([]RecordedShot, len(failures))
	for i, f := range failures {
		r.Shots[i] = RecordedShot{Index: i, Outcome: "ok"}
		if f {
			r.Shots[i].Outcome = "fail"
		}
	}
	h, err := hash(r.Shots)
	if err != nil {
		return nil, err
	}
	r.RecordHash = h
	return r, nil
}

// validate checks the record is complete, ordered and untampered.
func (r *ShotRecord) validate() (fails, unknown int, err error) {
	if r == nil || r.Schema != ShotRecordSchema {
		return 0, 0, errors.New("record schema is not " + ShotRecordSchema)
	}
	if r.Provenance != "quell-simulation" && r.Provenance != "imported" {
		return 0, 0, errors.New("provenance must be quell-simulation or imported")
	}
	if r.Count != len(r.Shots) || r.Count < 1 {
		return 0, 0, errors.New("count does not match the shots, or the record is empty")
	}
	for i, s := range r.Shots {
		if s.Index != i {
			return 0, 0, fmt.Errorf("shot %d has index %d: the record is incomplete or reordered", i, s.Index)
		}
		switch s.Outcome {
		case "fail":
			fails++
		case "unknown":
			unknown++
		case "ok":
		default:
			return 0, 0, fmt.Errorf("shot %d has outcome %q", i, s.Outcome)
		}
	}
	h, err := hash(r.Shots)
	if err != nil {
		return 0, 0, err
	}
	if h != r.RecordHash {
		return 0, 0, errors.New("record_hash does not match the shots")
	}
	return fails, unknown, nil
}

// CertificateRequest selects a claim. Delta and the method are fixed before
// the data are seen; the martingale lambda grid is fixed by this schema.
type CertificateRequest struct {
	Claim             string  `json:"claim"`
	Delta             float64 `json:"delta"`            // 0 < delta < 1, default 0.05
	Target            float64 `json:"target,omitempty"` // p* for THRESHOLD_DECISION
	Method            string  `json:"method,omitempty"` // THRESHOLD_DECISION: historical-average, iid-rate, poisson-2610
	IIDDeclared       bool    `json:"iid_declared,omitempty"`
	ClusterK          int     `json:"cluster_k,omitempty"` // a cluster: >= K failures within W executions (default 3)
	ClusterW          int     `json:"cluster_w,omitempty"` // default: ~0.05 expected failures per window
	Blocks            int     `json:"blocks,omitempty"`    // dispersion blocks (default 20)
	AssuranceChecksum string  `json:"assurance_checksum,omitempty"`
}

// Diagnostics are descriptive and never certified.
type Diagnostics struct {
	Failures         int     `json:"failures"`
	Unknown          int     `json:"unknown"`
	Clusters         int     `json:"clusters"`
	LongestCluster   int     `json:"longest_cluster"`
	DispersionIndex  float64 `json:"dispersion_index"`
	DispersionPValue float64 `json:"dispersion_p_value"`
	ClusteringSigns  bool    `json:"clustering_signs"`
}

// Certificate is the quell-qec-certificate-v1 artifact.
type Certificate struct {
	Schema            string      `json:"schema"`
	AssuranceChecksum string      `json:"assurance_checksum,omitempty"`
	RecordHash        string      `json:"record_hash"`
	Provenance        string      `json:"provenance"`
	Claim             string      `json:"claim"`
	Target            float64     `json:"target,omitempty"`
	Method            string      `json:"method"`
	Delta             float64     `json:"delta"`
	N                 int         `json:"n"`
	Failures          int         `json:"failures"`
	Unknown           int         `json:"unknown"`
	Bound             float64     `json:"bound"`
	Decision          string      `json:"decision,omitempty"` // BELOW or NOT_BELOW
	Assumptions       []string    `json:"assumptions"`
	NotClaimed        []string    `json:"not_claimed"`
	Status            string      `json:"status"` // CERTIFIED, ASSUMPTION_DOUBTFUL, REFUSED
	Reason            string      `json:"reason,omitempty"`
	ReasonText        string      `json:"reason_text,omitempty"`
	Diagnostics       Diagnostics `json:"diagnostics"`
	SemanticHash      string      `json:"semantic_hash"`
	Checksum          string      `json:"checksum"`
}

// MartingaleLambdas is the fixed 20-point grid geomspace(0.02, 5, 20).
var MartingaleLambdas = func() []float64 {
	out := make([]float64, 20)
	lo, hi := math.Log(0.02), math.Log(5.0)
	for i := range out {
		out[i] = math.Exp(lo + (hi-lo)*float64(i)/19)
	}
	out[0], out[19] = 0.02, 5.0
	return out
}()

// MartingaleUpper bounds the average conditional failure probability of the
// n executions, simultaneously for every prefix, under arbitrary dependence:
// min over the grid of (lam k + ln(G/delta)) / (n (1 - e^-lam)).
func MartingaleUpper(k, n int, delta float64) float64 {
	g := float64(len(MartingaleLambdas))
	best := math.Inf(1)
	for _, lam := range MartingaleLambdas {
		v := (lam*float64(k) + math.Log(g/delta)) / (float64(n) * (1 - math.Exp(-lam)))
		best = math.Min(best, v)
	}
	return best
}

// ClopperPearsonUpper is the exact one-sided (1-delta) upper bound for an
// IID failure rate: the (1-delta) quantile of Beta(k+1, n-k).
func ClopperPearsonUpper(k, n int, delta float64) float64 {
	if k >= n {
		return 1
	}
	a, b := float64(k+1), float64(n-k)
	lo, hi := 0.0, 1.0
	for i := 0; i < 200 && hi-lo > 1e-16; i++ {
		mid := (lo + hi) / 2
		if regIncBeta(a, b, mid) < 1-delta {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// PoissonThresholdUpper is the statistical step of arXiv:2610.16401:
// chi2^{-1}(1-delta; 2(k+1)) / (2n), i.e. the (1-delta) quantile of
// Gamma(k+1) divided by n. Valid only under IID assumptions.
func PoissonThresholdUpper(k, n int, delta float64) float64 {
	a := float64(k + 1)
	lo, hi := 0.0, a+50*math.Sqrt(a)+50
	for i := 0; i < 300 && hi-lo > 1e-15*math.Max(1, hi); i++ {
		mid := (lo + hi) / 2
		if regLowerGamma(a, mid) < 1-delta {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2 / float64(n)
}

// Certify computes a certificate from a validated record.
func Certify(record *ShotRecord, req CertificateRequest) (*Certificate, error) {
	if req.Delta == 0 {
		req.Delta = 0.05
	}
	if !(req.Delta > 0 && req.Delta < 1) {
		return nil, errors.New("delta must be in (0, 1)")
	}
	c := &Certificate{Schema: CertificateSchema, AssuranceChecksum: req.AssuranceChecksum, Claim: req.Claim, Delta: req.Delta,
		NotClaimed: []string{"long-run device logical error rate", "next execution or any future window", "any single execution or the worst case", "trap-based accreditation", "hardware fault tolerance"}}
	if r, ok := refusedClaims[req.Claim]; ok {
		c.Status, c.Reason, c.ReasonText = "REFUSED", r[0], r[1]
		return c, c.seal()
	}
	fails, unknown, err := record.validate()
	if err != nil {
		c.Status, c.Reason, c.ReasonText = "REFUSED", "INVALID_RECORD", err.Error()
		return c, c.seal()
	}
	c.RecordHash, c.Provenance, c.N, c.Failures, c.Unknown = record.RecordHash, record.Provenance, record.Count, fails, unknown
	c.Diagnostics = diagnose(record, req)
	k := fails + unknown // unknown outcomes count as failures
	base := []string{"complete ordered record; no executions removed after their outcomes were seen", "delta and method fixed before the data", "unknown outcomes counted as failures"}
	iid := func() ([]string, bool) {
		switch {
		case record.Provenance == "quell-simulation":
			return []string{"executions independent with one common rate (seeded simulation under the declared IID channel)"}, true
		case req.IIDDeclared:
			return []string{"executions independent with one common rate: asserted by the user, not verified"}, true
		}
		return nil, false
	}
	refuseIID := func() (*Certificate, error) {
		c.Status, c.Reason, c.ReasonText = "REFUSED", "IID_NOT_DECLARED", "an IID rate bound on imported data needs iid_declared; use HISTORICAL_AVERAGE_UPPER, which needs no independence"
		return c, c.seal()
	}
	c.Status = "CERTIFIED"
	switch req.Claim {
	case ClaimHistoricalAverage:
		c.Method = "martingale-chernoff-ville-20"
		c.Bound = MartingaleUpper(k, c.N, req.Delta)
		c.Assumptions = append(base, "no independence or stationarity assumed; bound holds for every prefix (time-uniform)")
	case ClaimIIDRate:
		a, ok := iid()
		if !ok {
			return refuseIID()
		}
		c.Method = "clopper-pearson-one-sided"
		c.Bound = ClopperPearsonUpper(k, c.N, req.Delta)
		c.Assumptions = append(base, a...)
		if c.Diagnostics.ClusteringSigns {
			c.Status = "ASSUMPTION_DOUBTFUL"
		}
	case ClaimThreshold:
		if !(req.Target > 0 && req.Target < 1) {
			return nil, errors.New("THRESHOLD_DECISION needs a target in (0, 1)")
		}
		c.Target = req.Target
		switch req.Method {
		case "", "historical-average":
			c.Method = "martingale-chernoff-ville-20"
			c.Bound = MartingaleUpper(k, c.N, req.Delta)
			c.Assumptions = append(base, "decision on the historical average; no independence assumed")
		case "iid-rate", "poisson-2610":
			a, ok := iid()
			if !ok {
				return refuseIID()
			}
			if req.Method == "iid-rate" {
				c.Method, c.Bound = "clopper-pearson-one-sided", ClopperPearsonUpper(k, c.N, req.Delta)
			} else {
				c.Method, c.Bound = "poisson-threshold-2610.16401", PoissonThresholdUpper(k, c.N, req.Delta)
			}
			c.Assumptions = append(base, a...)
			if c.Diagnostics.ClusteringSigns {
				c.Status = "ASSUMPTION_DOUBTFUL"
			}
		default:
			return nil, fmt.Errorf("unknown threshold method %q", req.Method)
		}
		c.Decision = "NOT_BELOW"
		if c.Bound < req.Target {
			c.Decision = "BELOW"
		}
	default:
		return nil, fmt.Errorf("unknown claim %q", req.Claim)
	}
	return c, c.seal()
}

// ReplayCertificate recomputes a certificate from its record and request and
// fails if anything differs.
func ReplayCertificate(c *Certificate, record *ShotRecord, req CertificateRequest) error {
	got, err := Certify(record, req)
	if err != nil {
		return err
	}
	if got.Checksum != c.Checksum {
		return errors.New("certificate does not replay: recomputed checksum differs")
	}
	return nil
}

func (c *Certificate) seal() error {
	sem, err := hash(struct {
		Schema, Record, Claim, Method, Status, Reason, Decision string
		Target, Delta, Bound                                    float64
		N, Failures, Unknown                                    int
	}{c.Schema, c.RecordHash, c.Claim, c.Method, c.Status, c.Reason, c.Decision, c.Target, c.Delta, c.Bound, c.N, c.Failures, c.Unknown})
	if err != nil {
		return err
	}
	c.SemanticHash, c.Checksum = sem, ""
	sum, err := hash(c)
	if err != nil {
		return err
	}
	c.Checksum = sum
	return nil
}

// diagnose reports failure clusters and the dispersion of block counts. A
// dispersion test p-value below 0.01, or a cluster under the declared rule,
// marks IID claims ASSUMPTION_DOUBTFUL.
func diagnose(r *ShotRecord, req CertificateRequest) Diagnostics {
	k, w, b := req.ClusterK, req.ClusterW, req.Blocks
	if k < 2 {
		k = 3
	}
	if w < 1 { // default: about 0.05 expected failures per window under IID
		total := 0
		for _, sh := range r.Shots {
			if sh.Outcome != "ok" {
				total++
			}
		}
		w = max(10, int(0.05*float64(len(r.Shots))/float64(max(1, total))))
	}
	if b < 2 {
		b = 20
	}
	var d Diagnostics
	var failIdx []int
	for i, s := range r.Shots {
		switch s.Outcome {
		case "fail":
			d.Failures++
			failIdx = append(failIdx, i)
		case "unknown":
			d.Unknown++
			failIdx = append(failIdx, i)
		}
	}
	// Clusters: maximal groups of failures where every K consecutive
	// failures fit within W executions.
	inCluster := make([]bool, len(failIdx))
	for i := 0; i+k-1 < len(failIdx); i++ {
		if failIdx[i+k-1]-failIdx[i] < w {
			for j := i; j < i+k; j++ {
				inCluster[j] = true
			}
		}
	}
	for i := 0; i < len(failIdx); {
		if !inCluster[i] {
			i++
			continue
		}
		j := i
		for j+1 < len(failIdx) && inCluster[j+1] && failIdx[j+1]-failIdx[j] < w {
			j++
		}
		d.Clusters++
		d.LongestCluster = max(d.LongestCluster, failIdx[j]-failIdx[i]+1)
		i = j + 1
	}
	// Dispersion index of failure counts in b equal blocks; under IID,
	// (b-1) * D is approximately chi-square with b-1 degrees of freedom.
	n := len(r.Shots)
	if n >= b && len(failIdx) > 0 {
		counts := make([]float64, b)
		size := n / b
		for _, i := range failIdx {
			if blk := i / size; blk < b {
				counts[blk]++
			}
		}
		mean, ss := 0.0, 0.0
		for _, c := range counts {
			mean += c
		}
		mean /= float64(b)
		for _, c := range counts {
			ss += (c - mean) * (c - mean)
		}
		if mean > 0 {
			variance := ss / float64(b-1)
			d.DispersionIndex = variance / mean
			stat := float64(b-1) * d.DispersionIndex
			d.DispersionPValue = 1 - regLowerGamma(float64(b-1)/2, stat/2)
		} else {
			d.DispersionPValue = 1
		}
	} else {
		d.DispersionPValue = 1
	}
	d.ClusteringSigns = d.Clusters > 0 || d.DispersionPValue < 0.01
	return d
}

// regIncBeta is the regularized incomplete beta function I_x(a, b).
func regIncBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a + b)
	lb, _ := math.Lgamma(a)
	lc, _ := math.Lgamma(b)
	front := math.Exp(la - lb - lc + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		return front * betaCF(a, b, x) / a
	}
	return 1 - front*betaCF(b, a, 1-x)/b
}

// betaCF evaluates the incomplete beta continued fraction (modified Lentz).
func betaCF(a, b, x float64) float64 {
	const tiny = 1e-300
	qab, qap, qam := a+b, a+1, a-1
	c, d := 1.0, 1-qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m <= 10000; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < 1e-16 {
			break
		}
	}
	return h
}

// regLowerGamma is the regularized lower incomplete gamma P(a, x).
func regLowerGamma(a, x float64) float64 {
	if x <= 0 {
		return 0
	}
	lg, _ := math.Lgamma(a)
	if x < a+1 {
		sum, term, ap := 1/a, 1/a, a
		for i := 0; i < 100000; i++ {
			ap++
			term *= x / ap
			sum += term
			if math.Abs(term) < math.Abs(sum)*1e-17 {
				break
			}
		}
		return sum * math.Exp(-x+a*math.Log(x)-lg)
	}
	const tiny = 1e-300
	b := x + 1 - a
	c, d := 1/tiny, 1/b
	h := d
	for i := 1; i <= 100000; i++ {
		an := -float64(i) * (float64(i) - a)
		b += 2
		d = an*d + b
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = b + an/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < 1e-17 {
			break
		}
	}
	return 1 - math.Exp(-x+a*math.Log(x)-lg)*h
}

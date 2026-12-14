package qec

import (
	"math"
	"math/rand"
	"testing"
)

// Reference values computed independently with numpy/scipy 1.18.1.
var certRef = []struct {
	k, n          int
	delta         float64
	mart, cp, poi float64
}{
	{0, 1000, 0.05, 0.006032108574978918, 0.002991249545095295, 0.0029957322735539894},
	{1, 1000, 0.05, 0.009221967324577834, 0.004734993575499777, 0.004743864518390577},
	{5, 10000, 0.05, 0.001717100094960475, 0.0010510137186384818, 0.0010513034908741536},
	{37, 20000, 0.05, 0.0031136130550019495, 0.002433063700344223, 0.002433774259475824},
	{250, 50000, 0.05, 0.0061765809689146925, 0.005550772968491891, 0.005552307852213896},
	{0, 200000, 0.05, 3.0160542874894597e-05, 1.4978549188181866e-05, 1.4978661367769948e-05},
	{1200, 1000000, 0.05, 0.0013251409585944398, 0.0012585291000706425, 0.0012585659648528614},
	{0, 1000, 0.01, 0.007652464358804094, 0.004594582648473037, 0.00460517018598809},
	{1, 1000, 0.01, 0.011058317858012878, 0.006619668395648625, 0.006638352067993811},
	{5, 10000, 0.01, 0.0019502377736941815, 0.001310316998309211, 0.0013108483652767926},
	{37, 20000, 0.01, 0.0033120980626997498, 0.0026884344038959293, 0.0026895636195153104},
	{250, 50000, 0.01, 0.0063501457711817415, 0.005784120856418189, 0.005786398268260703},
	{0, 200000, 0.01, 3.8262321794020474e-05, 2.3025585837069598e-05, 2.302585092994045e-05},
	{1200, 1000000, 0.01, 0.0013402611031918974, 0.0012830348651915002, 0.0012830881843207392},
}

func TestCertificateBoundsMatchReference(t *testing.T) {
	for _, c := range certRef {
		if d := math.Abs(MartingaleUpper(c.k, c.n, c.delta) - c.mart); d > 1e-12 {
			t.Errorf("martingale k=%d n=%d delta=%g off by %g", c.k, c.n, c.delta, d)
		}
		if d := math.Abs(ClopperPearsonUpper(c.k, c.n, c.delta) - c.cp); d > 1e-12 {
			t.Errorf("clopper-pearson k=%d n=%d delta=%g off by %g", c.k, c.n, c.delta, d)
		}
		if d := math.Abs(PoissonThresholdUpper(c.k, c.n, c.delta) - c.poi); d > 1e-12 {
			t.Errorf("poisson k=%d n=%d delta=%g off by %g", c.k, c.n, c.delta, d)
		}
	}
}

// burstRun draws one run: background rate p0, bursts that start with rate
// onset per execution and last dur executions at rate pb. It returns the
// outcomes and the average conditional failure probability (the target of
// HISTORICAL_AVERAGE_UPPER).
func burstRun(rng *rand.Rand, n int, p0, pb, onset float64, dur int) ([]bool, float64) {
	out := make([]bool, n)
	sum, left := 0.0, 0
	for i := range out {
		if left == 0 && rng.Float64() < onset {
			left = dur
		}
		p := p0
		if left > 0 {
			p, left = pb, left-1
		}
		sum += p
		out[i] = rng.Float64() < p
	}
	return out, sum / float64(n)
}

func TestCertificateCoverageUnderBursts(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	const runs, n = 400, 20000
	for _, sc := range []struct {
		name         string
		onset        float64
		wantDoubtful bool
	}{{"iid", 0, false}, {"bursts", 1e-4, true}} {
		covered, doubtful, withBurst := 0, 0, 0
		for r := 0; r < runs; r++ {
			out, truth := burstRun(rng, n, 1e-3, 0.05, sc.onset, 200)
			rec, err := NewShotRecord(out, "imported")
			if err != nil {
				t.Fatal(err)
			}
			c, err := Certify(rec, CertificateRequest{Claim: ClaimHistoricalAverage})
			if err != nil || c.Status != "CERTIFIED" {
				t.Fatalf("certify: %v %+v", err, c)
			}
			if truth <= c.Bound {
				covered++
			}
			if truth > 1.05e-3 {
				withBurst++
				if c.Diagnostics.ClusteringSigns {
					doubtful++
				}
			} else if c.Diagnostics.ClusteringSigns {
				doubtful += 0 // counted below for the IID false-alarm rate
			}
			if sc.onset == 0 && c.Diagnostics.ClusteringSigns {
				doubtful++
			}
		}
		cov := float64(covered) / runs
		if cov < 0.95 {
			t.Fatalf("%s: historical-average coverage %.3f < 0.95", sc.name, cov)
		}
		if sc.wantDoubtful {
			if withBurst == 0 || float64(doubtful)/float64(withBurst) < 0.8 {
				t.Fatalf("bursts flagged in %d of %d runs that contained one", doubtful, withBurst)
			}
		} else if float64(doubtful)/runs > 0.05 {
			t.Fatalf("iid: clustering false alarms in %d of %d runs", doubtful, runs)
		}
		t.Logf("%s: coverage %.3f, flagged %d (runs with a burst: %d)", sc.name, cov, doubtful, withBurst)
	}
}

func TestCertificateRefusalsReplayAndTamper(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	out, _ := burstRun(rng, 5000, 2e-3, 0, 0, 0)
	rec, _ := NewShotRecord(out, "imported")
	for claim, code := range map[string]string{"LONG_RUN_RATE": "UNSUPPORTED_LONG_RUN", "NEXT_EXECUTION": "UNSUPPORTED_FUTURE", "PER_SHOT": "UNSUPPORTED_PER_SHOT", "ACCREDITATION": "NOT_IMPLEMENTED", "HARDWARE_FAULT_TOLERANCE": "NOT_ESTABLISHED"} {
		c, err := Certify(rec, CertificateRequest{Claim: claim})
		if err != nil || c.Status != "REFUSED" || c.Reason != code {
			t.Fatalf("%s: got %v %+v", claim, err, c)
		}
	}
	// IID on imported data needs a declaration.
	if c, _ := Certify(rec, CertificateRequest{Claim: ClaimIIDRate}); c.Reason != "IID_NOT_DECLARED" {
		t.Fatalf("expected IID_NOT_DECLARED, got %+v", c)
	}
	c, err := Certify(rec, CertificateRequest{Claim: ClaimIIDRate, IIDDeclared: true})
	if err != nil || c.Status != "CERTIFIED" || c.Assumptions[len(c.Assumptions)-1] != "executions independent with one common rate: asserted by the user, not verified" {
		t.Fatalf("declared IID: %v %+v", err, c)
	}
	req := CertificateRequest{Claim: ClaimThreshold, Target: 5e-3}
	th, err := Certify(rec, req)
	if err != nil || th.Decision != "BELOW" {
		t.Fatalf("threshold: %v %+v", err, th)
	}
	if err := ReplayCertificate(th, rec, req); err != nil {
		t.Fatal(err)
	}
	// One flipped outcome must break the record, and so the replay.
	bad := *rec
	bad.Shots = append([]RecordedShot(nil), rec.Shots...)
	bad.Shots[10].Outcome = map[string]string{"ok": "fail", "fail": "ok"}[bad.Shots[10].Outcome]
	if c, _ := Certify(&bad, req); c.Status != "REFUSED" || c.Reason != "INVALID_RECORD" {
		t.Fatalf("tampered record accepted: %+v", c)
	}
	if err := ReplayCertificate(th, &bad, req); err == nil {
		t.Fatal("replay accepted a tampered record")
	}
	// Removing an execution (reordering the record) is invalid too.
	short := *rec
	short.Shots = append(append([]RecordedShot(nil), rec.Shots[:5]...), rec.Shots[6:]...)
	short.Count = len(short.Shots)
	if c, _ := Certify(&short, req); c.Reason != "INVALID_RECORD" {
		t.Fatalf("incomplete record accepted: %+v", c)
	}
}

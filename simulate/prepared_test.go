package simulate

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
)

const preparedFixture = "PARAM theta : angle\nRY theta 0\nCNOT 0 1\nRY theta 1\nMEASURE\n"

func TestPreparedSweepMatchesDirectExecution(t *testing.T) {
	ctx := context.Background()
	p, err := Prepare(preparedFixture)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]float64{nil, {"theta": math.Inf(1)}, {"other": 0}, {"theta": 1, "THETA": 1}} {
		if _, err := p.Bind(bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	meta := p.Metadata()
	meta.Parameters[0] = "mutated"
	if p.Metadata().Parameters[0] != "theta" {
		t.Fatal("metadata aliases program")
	}
	sets := []map[string]float64{{"theta": .1}, nil, {"theta": .7}}
	opt := PreparedRunOptions{Options: Options{Shots: 128, Seed: 17}}
	got, err := p.Sweep(ctx, sets, opt, 3)
	if err != nil {
		t.Fatal(err)
	}
	single, err := p.Sweep(ctx, sets, opt, 1)
	if err != nil || !reflect.DeepEqual(single, got) {
		t.Fatalf("parallel result differs: %v", err)
	}
	if got[1].Error == "" || got[0].Seed == got[2].Seed {
		t.Fatalf("%+v", got)
	}
	for _, i := range []int{0, 2} {
		src := strings.ReplaceAll(strings.TrimPrefix(preparedFixture, "PARAM theta : angle\n"), "theta", fmt.Sprint(sets[i]["theta"]))
		direct, err := Prepare(src)
		if err != nil {
			t.Fatal(err)
		}
		bound, err := direct.Bind(nil)
		if err != nil {
			t.Fatal(err)
		}
		opt.Seed = got[i].Seed
		result, err := bound.Execute(ctx, opt)
		if err != nil || !reflect.DeepEqual(result.Counts, got[i].Counts) {
			t.Fatalf("direct execution differs: %v", err)
		}
	}
	bound, _ := p.Bind(sets[0])
	if _, err := bound.Execute(ctx, PreparedRunOptions{MaxMemoryBytes: 1}); err == nil {
		t.Fatal("memory guard accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.Sweep(canceled, sets, opt, 1); err != context.Canceled {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestProgramCacheSingleFlightAndEviction(t *testing.T) {
	c := NewProgramCache(4500)
	ctx := context.Background()
	var wg sync.WaitGroup
	programs := make([]*PreparedProgram, 16)
	for i := range programs {
		wg.Go(func() {
			p, _, err := c.Prepare(ctx, preparedFixture, false)
			if err != nil {
				t.Error(err)
			}
			programs[i] = p
		})
	}
	wg.Wait()
	for _, p := range programs {
		if p != programs[0] {
			t.Fatal("duplicate preparation")
		}
	}
	if s := c.Stats(); s.Misses != 1 || s.Hits != 15 {
		t.Fatalf("%+v", s)
	}
	next, hit, err := c.Prepare(ctx, preparedFixture+"\nH 1\n", false)
	if err != nil || hit || next.Metadata().SourceSHA256 == programs[0].Metadata().SourceSHA256 {
		t.Fatal("source cache did not invalidate")
	}
	if c.Stats().Evictions != 1 {
		t.Fatalf("%+v", c.Stats())
	}
	if _, hit, err := c.Prepare(ctx, preparedFixture, true); err != nil || hit {
		t.Fatal("cache bypass failed", err)
	}
}

func BenchmarkPreparedRuns(b *testing.B) {
	for _, size := range []int{10, 100, 1000} {
		for _, reuse := range []bool{false, true} {
			b.Run(fmt.Sprintf("sets=%d/reuse=%t", size, reuse), func(b *testing.B) {
				p, err := Prepare(preparedFixture)
				if err != nil {
					b.Fatal(err)
				}
				opt := PreparedRunOptions{Options: Options{Shots: 16, Seed: 17}}
				b.ReportAllocs()
				for b.Loop() {
					for i := range size {
						if !reuse {
							p, err = Prepare(preparedFixture)
							if err != nil {
								b.Fatal(err)
							}
						}
						run, err := p.Bind(map[string]float64{"theta": float64(i) / 128})
						if err != nil {
							b.Fatal(err)
						}
						if _, err := run.Execute(context.Background(), opt); err != nil {
							b.Fatal(err)
						}
					}
				}
			})
		}
	}
	c := NewProgramCache(1 << 20)
	c.Prepare(context.Background(), preparedFixture, false)
	b.Run("cache-hit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, hit, err := c.Prepare(context.Background(), preparedFixture, false); !hit || err != nil {
				b.Fatal(hit, err)
			}
		}
	})
}

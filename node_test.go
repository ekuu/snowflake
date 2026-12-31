package snowflake

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestNewRejectsInvalidConfig(t *testing.T) {
	t.Setenv(nodeIDEnv, "")
	for _, opt := range []Option{
		WithNode(64), WithNodeBits(21), WithNodeBits(22), WithNodeBits(255),
		WithEpoch(time.Now().Add(time.Hour)), WithEpoch(time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)),
		nil, WithOptions(NewOptions().Append(nil)),
	} {
		if _, err := New(opt); err == nil {
			t.Errorf("invalid option %T accepted", opt)
		}
	}
}

func TestNodeOptions(t *testing.T) {
	t.Setenv(nodeIDEnv, "4")
	n := MustNew()
	if id := n.Gen(); id.Node(n) != 4 || id.IsGlobal(n) || n.NodeBits() != 6 || n.StepBits() != 15 {
		t.Fatalf("unexpected defaults: %+v", n.Layout().Parse(id))
	}
	opts := NewOptions().GlobalFlag(true).NodeBits(10).Node(0).Append(SkipOption())
	snapshot := WithOptions(opts)
	opts.Append(snapshot).Node(9)
	n = MustNew(snapshot)
	if id := n.MustGen(); id.Node(n) != 0 || !id.IsGlobal(n) || n.NodeBits() != 10 || n.StepBits() != 11 {
		t.Fatalf("options changed: %+v", n.Layout().Parse(id))
	}
	for _, value := range []string{"-1", "64", "invalid"} {
		t.Setenv(nodeIDEnv, value)
		if _, err := New(); err == nil {
			t.Errorf("accepted node env %q", value)
		}
		d := newDefaultNode()
		if d.Gen() != InvalidID {
			t.Errorf("issued ID for invalid node env %q", value)
		}
		if _, err := d.Alloc(1); err == nil {
			t.Errorf("ignored default node error %q", value)
		}
		if _, err := New(WithNode(0)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSingleIDAPI(t *testing.T) {
	var nodeGen func(*Node) ID = (*Node).Gen
	var packageGen func() ID = Gen
	old := DefaultNode
	t.Cleanup(func() { DefaultNode = old })
	DefaultNode = MustNew(WithNode(7))
	first := nodeGen(DefaultNode)
	second := packageGen()
	if first == InvalidID || second <= first || second.Node(DefaultNode) != 7 || MustGen() <= second {
		t.Fatalf("unexpected default sequence %d, %d", first, second)
	}
	for _, n := range []*Node{nil, {}} {
		if id := n.Gen(); id != InvalidID {
			t.Fatalf("uninitialized generator returned %d", id)
		}
	}
}

func TestSequenceAndRollback(t *testing.T) {
	n := MustNew(WithNode(1), WithGlobalFlag(true), WithNodeBits(19)) // 4 IDs per ms
	// Elapsed time is supplied explicitly so the test doesn't depend on scheduler timing.
	for _, tc := range []struct {
		elapsed   time.Duration
		count     uint64
		timestamp int64
		step      uint64
		wait      time.Duration
	}{
		{10 * time.Millisecond, 1, 10, 0, 0},
		{8 * time.Millisecond, 1, 10, 1, 0},
		{10*time.Millisecond + 750*time.Microsecond, 3, 0, 0, 250 * time.Microsecond},
		{10*time.Millisecond + 800*time.Microsecond, 2, 10, 3, 0},
		{9 * time.Millisecond, 1, 0, 0, 2 * time.Millisecond},
		{11 * time.Millisecond, 3, 11, 3, 0},
		{20 * time.Millisecond, 1, 20, 2, 0},
	} {
		id, wait := n.tryAlloc(tc.count, tc.elapsed)
		if wait != tc.wait || id.Timestamp() != tc.timestamp || id.Step(n) != tc.step {
			t.Fatalf("%+v: got ID %d, wait=%v", tc, id, wait)
		}
		if wait > 0 && id != InvalidID || wait == 0 && (id.Node(n) != 1 || !id.IsGlobal(n)) {
			t.Fatalf("unexpected ID %d for %+v", id, tc)
		}
	}
}

func TestGenWaitsForNextMillisecond(t *testing.T) {
	n := MustNew(WithNode(1), WithNodeBits(20)) // two IDs per millisecond
	first := n.MustAlloc(2)
	next := n.Gen()
	if next.Timestamp() <= first.Timestamp() || next.Timestamp() > time.Since(n.start).Milliseconds() || next.Step(n) != 1 {
		t.Fatalf("first=%d next=%d", first, next)
	}
}

func TestOffsetRotation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		option Option
		period int
	}{
		{"default", SkipOption(), 1024},
		{"disabled", WithMaxVibrationOffset(0), 1},
		{"inclusive", WithOptions(NewOptions().MaxVibrationOffset(2)), 3},
		{"small layout", WithNodeBits(20), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := MustNew(WithNode(1), tc.option)
			var prev ID
			for i := 0; i < 2*tc.period+1; i++ {
				// Idle milliseconds must not advance the rotation.
				id, wait := n.tryAlloc(1, time.Duration(10*i)*time.Millisecond)
				if wait != 0 || id <= prev || id.Step(n) != uint64(i%tc.period) {
					t.Fatalf("tick %d: got %d, step=%d wait=%v", i, id, id.Step(n), wait)
				}
				prev = id
			}
		})
	}
	for _, max := range []uint64{4, ^uint64(0)} {
		if _, err := New(WithNode(0), WithMaxVibrationOffset(max), WithNodeBits(19)); err == nil {
			t.Fatalf("accepted max offset %d for a 2-bit sequence", max)
		}
	}
}

func TestOffsetDistribution(t *testing.T) {
	n := MustNew(WithNode(1), WithMaxVibrationOffset(7))
	var buckets [8]int
	for i := 1; i <= 10000; i++ {
		id, wait := n.tryAlloc(1, time.Duration(i)*time.Millisecond)
		if wait != 0 || id == InvalidID {
			t.Fatal("failed to issue ID")
		}
		buckets[id%8]++
	}
	for _, num := range buckets {
		if num != 1250 {
			t.Fatalf("unexpected distribution %v", buckets)
		}
	}
}

func TestZeroSequence(t *testing.T) {
	// At the epoch, a nonzero node or global flag makes sequence 0 valid.
	for _, opts := range [][]Option{{WithNode(1)}, {WithNode(0), WithGlobalFlag(true)}} {
		n := MustNew(opts...)
		id, wait := n.tryAlloc(1, 0)
		if id == InvalidID || wait != 0 || id.Step(n) != 0 || n.Layout().Parse(id).Sequence != 0 {
			t.Fatalf("lost sequence zero: id=%d wait=%v", id, wait)
		}
	}
	n := MustNew(WithNode(0), WithNodeBits(19))
	end, wait := n.tryAlloc(3, 0)
	if wait != 0 || end != 3 {
		t.Fatalf("expected range [1,3], got end=%d wait=%v", end, wait)
	}
	// A full batch at timestamp 0 must wait and leave the first offset unused.
	n = MustNew(WithNode(0), WithNodeBits(19))
	if id, wait := n.tryAlloc(4, 250*time.Microsecond); id != InvalidID || wait != 750*time.Microsecond {
		t.Fatalf("all-zero ID in range: %d wait=%v", id, wait)
	}
	if id, wait := n.tryAlloc(1, time.Millisecond); wait != 0 || id == InvalidID || id.Step(n) != 0 {
		t.Fatalf("first nonzero timestamp: %d wait=%v", id, wait)
	}
}

func TestBatchOffset(t *testing.T) {
	n := MustNew(WithNode(1), WithNodeBits(19), WithMaxVibrationOffset(3))
	// Capacity 4. Clamping the actual start must not alter the rotation.
	for i, tc := range []struct{ count, first, last uint64 }{
		{1, 0, 0}, {4, 0, 3}, {3, 1, 3}, {1, 3, 3}, {2, 0, 1},
	} {
		end, wait := n.tryAlloc(tc.count, time.Duration(i+1)*time.Millisecond)
		start := end - ID(tc.count-1)
		if wait != 0 || start.Step(n) != tc.first || end.Step(n) != tc.last || start.Timestamp() != end.Timestamp() {
			t.Fatalf("tick %d: batch=%d got [%d,%d], wait=%v", i, tc.count, start.Step(n), end.Step(n), wait)
		}
	}
}

func TestAllocRange(t *testing.T) {
	n := MustNew(WithNode(63))
	if r, err := n.AllocRange(0); err == nil || r != (Range{}) {
		t.Fatal("accepted zero range")
	}
	for _, count := range []uint64{0, 32769, ^uint64(0)} {
		if _, err := n.Alloc(count); err == nil {
			t.Fatalf("allowed count=%d", count)
		}
	}
	first := n.Gen()
	r, err := n.AllocRange(32768)
	if err != nil || r.Start <= first || r.End-r.Start != 32767 || r.Start.Timestamp() != r.End.Timestamp() || r.Start.Step(n) != 0 || r.End.Step(n) != 32767 {
		t.Fatalf("invalid range %+v after %d: %v", r, first, err)
	}
	if id := n.MustAlloc(32768); id.Step(n) != 32767 || id <= r.End {
		t.Fatalf("invalid upper endpoint %d", id)
	}
}

func TestTimestampLimit(t *testing.T) {
	n := MustNew(WithNode(63), WithGlobalFlag(true))
	id, wait := n.tryAlloc(32768, time.Duration(maxTimestamp)*time.Millisecond)
	if wait != 0 || id != 1<<63-1 {
		t.Fatalf("last valid ID %d, wait %v", id, wait)
	}
	if got := n.Gen(); got != InvalidID {
		t.Fatalf("sequence wrapped: %d", got)
	}
	if _, err := n.Alloc(1); !errors.Is(err, ErrTimestampOverflow) {
		t.Fatalf("overflow: %v", err)
	}
	expired := MustNew(WithNode(1))
	expired.start = time.Now().Add(-time.Duration(maxTimestamp+1) * time.Millisecond)
	if got := expired.Gen(); got != InvalidID {
		t.Fatalf("timestamp wrapped: %d", got)
	}
	if _, err := expired.AllocRange(1); !errors.Is(err, ErrTimestampOverflow) {
		t.Fatalf("overflow: %v", err)
	}
}

func TestConcurrentAllocations(t *testing.T) {
	const workers, calls, batch = 8, 1000, 10
	n := MustNew(WithNode(1), WithNodeBits(10))
	var wg sync.WaitGroup
	results := make(chan Range, 2*workers*calls)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < calls; j++ {
				first := n.Gen()
				results <- Range{Start: first, End: first}
				r, err := n.AllocRange(batch - 1)
				if err != nil {
					t.Error(err)
					return
				}
				results <- r
			}
		}()
	}
	wg.Wait()
	close(results)
	seen := make(map[ID]struct{}, workers*calls*batch)
	for r := range results {
		if r.Start == InvalidID || (r.End != r.Start && r.End-r.Start != batch-2) || r.Start.Timestamp() != r.End.Timestamp() {
			t.Fatalf("split batch %+v", r)
		}
		for id := r.Start; id <= r.End; id++ {
			if _, ok := seen[id]; ok {
				t.Fatalf("duplicate %d", id)
			}
			seen[id] = struct{}{}
		}
	}
	if len(seen) != workers*calls*batch {
		t.Fatalf("got %d IDs", len(seen))
	}
}

func BenchmarkGen(b *testing.B) {
	n := MustNew(WithNode(1))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n.Gen()
	}
}

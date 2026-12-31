package snowflake

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ekuu/snowflake/storage/file"
)

type memoryStorage struct {
	last              int64
	writes            int
	readErr, writeErr error
}

func (s *memoryStorage) Get() (int64, error) { return s.last, s.readErr }
func (s *memoryStorage) Save(v int64) error {
	s.writes++
	if s.writeErr == nil {
		s.last = v
	}
	return s.writeErr
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	t.Setenv(nodeIDEnv, "")
	for _, opt := range []Option{
		WithNode(64), WithNodeBits(21), WithNodeBits(22), WithNodeBits(255),
		WithEpoch(time.Now().Add(time.Hour)), WithEpoch(time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)),
		WithStorage(&memoryStorage{last: -1}), WithStorage(&memoryStorage{last: maxTimestamp}),
		WithStorage(&memoryStorage{last: maxTimestamp + 1}), nil, WithOptions(NewOptions().Append(nil)),
	} {
		if _, err := New(opt); err == nil {
			t.Errorf("invalid option %T accepted", opt)
		}
	}
	errRead := errors.New("read failed")
	if _, err := New(WithStorage(&memoryStorage{readErr: errRead})); !errors.Is(err, errRead) {
		t.Fatalf("read error: %v", err)
	}
}

func TestNodeOptions(t *testing.T) {
	t.Setenv(nodeIDEnv, "4")
	n := MustNew()
	if id := n.MustGen(); id.Node(n) != 4 || id.IsGlobal(n) || n.NodeBits() != 6 || n.StepBits() != 15 {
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
		if _, err := newDefaultNode().Gen(); err == nil {
			t.Errorf("ignored default node error %q", value)
		}
		if _, err := New(WithNode(0)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAllocAtRollback(t *testing.T) {
	n := MustNew(WithNode(1), WithGlobalFlag(true))
	for _, count := range []uint64{0, 32768, ^uint64(0)} {
		if _, err := n.Alloc(count); err == nil {
			t.Fatalf("allowed count=%d", count)
		}
	}
	for _, tc := range []struct {
		now       int64
		count     uint64
		timestamp int64
		step      uint64
	}{
		{10, 1, 10, 1},
		{10, 2, 10, 3},
		{8, 32764, 10, 32767},
		{8, 3, 11, 3},
		{11, 32767, 12, 32767},
		{20, 1, 20, 1},
	} {
		id, err := n.allocAt(tc.count, tc.now)
		if err != nil || id.Timestamp() != tc.timestamp || id.Step(n) != tc.step || id.Node(n) != 1 || !id.IsGlobal(n) {
			t.Fatalf("%+v: got ID %d, err=%v", tc, id, err)
		}
	}
}

func TestAllocRange(t *testing.T) {
	n := MustNew(WithNode(63))
	if r, err := n.AllocRange(0); err == nil || r != (Range{}) {
		t.Fatal("accepted zero range")
	}
	first := n.MustGen()
	r, err := n.AllocRange(32767)
	if err != nil || r.Start <= first || r.End-r.Start != 32766 || r.Start.Timestamp() != r.End.Timestamp() || r.Start.Step(n) != 1 || r.End.Step(n) != 32767 {
		t.Fatalf("invalid range %+v after %d: %v", r, first, err)
	}
	if id := n.MustAlloc(32767); id.Step(n) != 32767 || id <= r.End {
		t.Fatalf("invalid upper endpoint %d", id)
	}
}

func TestReservationFailureAndRetry(t *testing.T) {
	offline := errors.New("storage offline")
	s := &memoryStorage{writeErr: offline}
	n := MustNew(WithStorage(s), WithNode(0))
	for i := 0; i < 2; i++ {
		if id, err := n.allocAt(1, 1000); id != 0 || !errors.Is(err, offline) {
			t.Fatalf("failed reservation issued %d, err=%v", id, err)
		}
	}
	s.writeErr = nil
	first, err := n.allocAt(1, 1000)
	if err != nil || first.Step(n) != 1 || s.last < 1000 || s.writes != 3 {
		t.Fatalf("retry %d, %+v, %v", first, s, err)
	}
	// Exhaust the last reserved millisecond. Borrowing one more needs a new durable bound.
	last, err := n.allocAt(32767, s.last)
	if err != nil || last.Timestamp() != s.last || s.writes != 3 {
		t.Fatalf("unexpected write: %d %+v %v", last, s, err)
	}
	s.writeErr = offline
	if id, err := n.allocAt(1, 1); id != 0 || !errors.Is(err, offline) {
		t.Fatalf("borrowed unreserved time: %d, %v", id, err)
	}
	s.writeErr = nil
	next, err := n.allocAt(1, 1)
	if err != nil || next.Timestamp() != last.Timestamp()+1 || next.Step(n) != 1 || next.Timestamp() > s.last {
		t.Fatalf("borrow retry: %d %+v %v", next, s, err)
	}
	restarted := MustNew(WithStorage(s), WithNode(0))
	bound := s.last
	after, err := restarted.allocAt(1, 1)
	if err != nil || after.Timestamp() != bound+1 || after <= next {
		t.Fatalf("replayed reservation: %d, %v", after, err)
	}
}

func TestTimestampLimit(t *testing.T) {
	s := &memoryStorage{last: maxTimestamp - 1}
	n := MustNew(WithStorage(s), WithNode(63), WithGlobalFlag(true))
	id, err := n.allocAt(32767, 0)
	if err != nil || id != 1<<63-1 || s.last != maxTimestamp {
		t.Fatalf("last valid ID %d %+v %v", id, s, err)
	}
	for _, now := range []int64{0, maxTimestamp + 1} {
		if id, err := n.allocAt(1, now); id != 0 || !errors.Is(err, ErrTimestampOverflow) {
			t.Fatalf("overflow: %d, %v", id, err)
		}
	}
}

func TestFileRestartWithRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node-1")
	epoch := time.Now().Add(-time.Hour)
	var prev ID
	for i := 0; i < 3; i++ {
		s, err := file.NewStorage(path)
		if errors.Is(err, errors.ErrUnsupported) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		n := MustNew(WithNode(1), WithEpoch(epoch), WithStorage(s))
		// Emulate a clock that once reached two hours, then rolled back to one.
		id, err := n.allocAt(32767, 7_200_000)
		if err != nil || id <= prev {
			t.Fatalf("restart %d: id=%d prev=%d err=%v", i, id, prev, err)
		}
		prev = n.MustGen()
		bound, err := s.Get()
		if err != nil || prev <= id || prev.Timestamp() > bound {
			t.Fatalf("borrowed ID %d, bound=%d, err=%v", prev, bound, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentAllocations(t *testing.T) {
	const workers, calls, batch = 8, 1000, 10
	n := MustNew(WithNode(1), WithNodeBits(16))
	var wg sync.WaitGroup
	results := make(chan Range, workers*calls)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < calls; j++ {
				r, err := n.AllocRange(batch)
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
		if r.End-r.Start != batch-1 || r.Start.Timestamp() != r.End.Timestamp() {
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
		n.MustGen()
	}
}

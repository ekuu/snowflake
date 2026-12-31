// Package snowflake generates time-ordered IDs from a node number and a local sequence.
package snowflake

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
)

const (
	nodeIDEnv = "SNOWFLAKE_NODE_ID"
	// Reserve ahead to amortize durable writes. An unused tail is skipped on restart.
	reservationMillis int64 = 100
)

// ErrTimestampOverflow means the logical clock has exhausted the 41-bit timestamp.
var ErrTimestampOverflow = errors.New("snowflake: timestamp exceeds 41 bits")

// Storage belongs to one node. Get returns the inclusive upper bound of reserved
// milliseconds since its epoch, or zero for new storage. Save must make that
// bound durable before returning success. A failed write must not lower it.
type Storage interface {
	Get() (int64, error)
	Save(int64) error
}

// Node is safe for concurrent generation. Do not copy a Node or reuse its
// node number in another active generator with the same layout and flag.
type Node struct {
	mu      sync.Mutex
	layout  Layout
	prefix  uint64
	stepMax uint64
	storage Storage
	initErr error // only used if the package default could not be initialized

	time            int64
	step            uint64
	reservedThrough int64
}

// New validates all options before reading storage. WithNode takes precedence
// over SNOWFLAKE_NODE_ID, including when the explicit node number is zero.
func New(opts ...Option) (*Node, error) {
	var c config
	if err := optionGroup(opts).apply(&c); err != nil {
		return nil, err
	}
	layout, err := NewLayout(c.epoch, c.nodeBits)
	if err != nil {
		return nil, err
	}
	if !c.nodeSet {
		if raw := os.Getenv(nodeIDEnv); raw != "" {
			c.node, err = strconv.ParseUint(raw, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("snowflake: invalid %s: %w", nodeIDEnv, err)
			}
		}
	}
	if limit := calcMax(layout.nodeBits); c.node > limit {
		return nil, fmt.Errorf("snowflake: node %d exceeds maximum %d", c.node, limit)
	}
	elapsed := time.Since(layout.epoch)
	if elapsed < 0 {
		return nil, errors.New("snowflake: epoch is in the future")
	}
	if elapsed.Milliseconds() > maxTimestamp {
		return nil, ErrTimestampOverflow
	}

	n := &Node{
		layout:  layout,
		prefix:  c.node << layout.stepBits,
		stepMax: calcMax(layout.stepBits),
		storage: c.storage,
	}
	if c.globalFlag {
		n.prefix |= 1 << globalFlagShift
	}
	if n.storage != nil {
		last, err := n.storage.Get()
		if err != nil {
			return nil, fmt.Errorf("snowflake: read time reservation: %w", err)
		}
		if last < 0 {
			return nil, fmt.Errorf("snowflake: negative stored time %d", last)
		}
		if last >= maxTimestamp {
			return nil, ErrTimestampOverflow
		}
		// The old sequence is unknown, so never resume within the last reservation.
		n.time, n.reservedThrough = last+1, last
	}
	return n, nil
}

// MustNew is like New but panics on error.
func MustNew(opts ...Option) *Node {
	n, err := New(opts...)
	if err != nil {
		panic(err)
	}
	return n
}

func (n *Node) Layout() Layout  { return n.layout }
func (n *Node) NodeBits() uint8 { return n.layout.nodeBits }
func (n *Node) StepBits() uint8 { return n.layout.stepBits }

func (n *Node) Gen() (ID, error) { return n.Alloc(1) }
func (n *Node) MustGen() ID      { return n.MustAlloc(1) }

// Alloc reserves count consecutive IDs in one logical millisecond and returns
// the last ID (inclusive). Use AllocRange to obtain both endpoints.
func (n *Node) Alloc(count uint64) (ID, error) {
	return n.allocAt(count, time.Since(n.layout.epoch).Milliseconds())
}

func (n *Node) MustAlloc(count uint64) ID {
	id, err := n.Alloc(count)
	if err != nil {
		panic(err)
	}
	return id
}

// Range contains both endpoints of an allocation, inclusive.
type Range struct{ Start, End ID }

func (n *Node) AllocRange(count uint64) (Range, error) {
	end, err := n.Alloc(count)
	if err != nil {
		return Range{}, err
	}
	return Range{Start: end - ID(count-1), End: end}, nil
}

func (n *Node) allocAt(count uint64, now int64) (ID, error) {
	if n.initErr != nil {
		return 0, n.initErr
	}
	if count == 0 || count > n.stepMax {
		return 0, fmt.Errorf("snowflake: allocation size must be between 1 and %d, got %d", n.stepMax, count)
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	// Compute a candidate without touching committed state. During a rollback
	// keep using the logical clock; a batch must never straddle two milliseconds.
	timestamp, step := n.time, n.step
	if now > timestamp {
		timestamp, step = now, 0
	} else if step+count > n.stepMax {
		timestamp, step = timestamp+1, 0
	}
	if timestamp > maxTimestamp {
		return 0, ErrTimestampOverflow
	}
	if n.storage != nil && timestamp > n.reservedThrough {
		until := min(timestamp+reservationMillis-1, maxTimestamp)
		if err := n.storage.Save(until); err != nil {
			return 0, fmt.Errorf("snowflake: reserve logical time: %w", err)
		}
		n.reservedThrough = until
	}
	n.time, n.step = timestamp, step+count
	return ID(uint64(timestamp)<<timeShift | n.prefix | n.step), nil
}

// DefaultNode is configured from the environment at package initialization.
// Invalid settings are reported when generating IDs instead of panicking on import.
var DefaultNode = newDefaultNode()

func newDefaultNode() *Node {
	n, err := New()
	if err != nil {
		layout, _ := NewLayout(time.Time{}, 0)
		return &Node{layout: layout, initErr: err}
	}
	return n
}

func Gen() (ID, error)                       { return DefaultNode.Gen() }
func MustGen() ID                            { return DefaultNode.MustGen() }
func Alloc(step uint64) (ID, error)          { return DefaultNode.Alloc(step) }
func MustAlloc(step uint64) ID               { return DefaultNode.MustAlloc(step) }
func AllocRange(count uint64) (Range, error) { return DefaultNode.AllocRange(count) }

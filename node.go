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

const nodeIDEnv = "SNOWFLAKE_NODE_ID"

// InvalidID reserves the all-zero ID. A zero sequence alone is valid.
const InvalidID ID = 0

// ErrTimestampOverflow means the logical clock has exhausted the 41-bit timestamp.
var ErrTimestampOverflow = errors.New("snowflake: timestamp exceeds 41 bits")

// Node is an in-memory generator safe for concurrent use. Never copy a Node.
// Each active generator must have its own node number within its namespace.
type Node struct {
	layout             Layout
	prefix             uint64
	capacity           uint64
	maxVibrationOffset uint64
	start              time.Time
	initErr            error // only set on an invalid DefaultNode

	mu         sync.Mutex
	lastMillis int64
	nextStep   uint64
	nextOffset uint64
}

// New validates the configuration once. WithNode takes precedence over
// SNOWFLAKE_NODE_ID, including when the explicit node number is zero.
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
	// Anchor the epoch to the process's monotonic clock. A subsequent wall
	// clock adjustment cannot move this node's sequence backwards.
	now := time.Now()
	elapsed := now.Sub(layout.epoch)
	if elapsed < 0 {
		return nil, errors.New("snowflake: epoch is in the future")
	}
	if elapsed.Milliseconds() > maxTimestamp {
		return nil, ErrTimestampOverflow
	}
	capacity := uint64(1) << layout.stepBits
	maxOffset := min(uint64(1023), capacity-1)
	if c.maxVibrationOffset != nil {
		maxOffset = *c.maxVibrationOffset
		if maxOffset >= capacity {
			return nil, fmt.Errorf("snowflake: vibration offset %d exceeds maximum %d", maxOffset, capacity-1)
		}
	}
	n := &Node{
		layout:             layout,
		prefix:             c.node << layout.stepBits,
		capacity:           capacity,
		maxVibrationOffset: maxOffset,
		start:              now.Add(-elapsed),
		lastMillis:         -1,
	}
	if c.globalFlag {
		n.prefix |= 1 << globalFlagShift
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

// Gen returns the next ID, waiting for a new millisecond if needed.
// It returns InvalidID for an uninitialized node or an exhausted timestamp.
func (n *Node) Gen() ID {
	if n == nil || n.capacity == 0 {
		return InvalidID
	}
	return n.next(1)
}

// MustGen preserves the previous panic-on-failure contract.
func (n *Node) MustGen() ID { return n.MustAlloc(1) }

// Alloc reserves count consecutive IDs in one millisecond and returns
// the last ID (inclusive). Use AllocRange to obtain both endpoints.
func (n *Node) Alloc(count uint64) (ID, error) {
	if n.initErr != nil {
		return InvalidID, n.initErr
	}
	if count == 0 || count > n.capacity {
		return InvalidID, fmt.Errorf("snowflake: allocation size must be between 1 and %d, got %d", n.capacity, count)
	}
	id := n.next(count)
	if id == InvalidID {
		return InvalidID, ErrTimestampOverflow
	}
	return id, nil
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

// next handles validated requests. Sleep outside the lock so smaller batches
// can still use any remaining sequence numbers in the current millisecond.
func (n *Node) next(count uint64) ID {
	for {
		n.mu.Lock()
		id, wait := n.tryAlloc(count, time.Since(n.start))
		n.mu.Unlock()
		if wait == 0 {
			return id
		}
		time.Sleep(wait)
	}
}

// tryAlloc runs under mu. A positive wait means retry, without reserving
// future timestamps or consuming the unused part of this millisecond.
func (n *Node) tryAlloc(count uint64, elapsed time.Duration) (ID, time.Duration) {
	now := elapsed.Milliseconds()
	if now > maxTimestamp {
		return InvalidID, 0
	}
	if now > n.lastMillis {
		// Only the first allocation may lower the starting offset to fit a
		// whole batch. Later allocations must follow the previous endpoint.
		start := min(n.nextOffset, n.capacity-count)
		if now == 0 && n.prefix == 0 {
			// Skip the only sequence that would encode InvalidID. A full
			// batch must wait without advancing the rotation.
			if count == n.capacity {
				return InvalidID, time.Millisecond - elapsed
			}
			start = 1
		}
		n.lastMillis, n.nextStep = now, start
		if n.nextOffset == n.maxVibrationOffset {
			n.nextOffset = 0
		} else {
			n.nextOffset++
		}
	}
	if n.nextStep+count > n.capacity {
		if n.lastMillis == maxTimestamp {
			return InvalidID, 0
		}
		return InvalidID, time.Duration(n.lastMillis+1)*time.Millisecond - elapsed
	}
	n.nextStep += count
	return ID(uint64(n.lastMillis)<<timeShift | n.prefix | (n.nextStep - 1)), 0
}

// DefaultNode is configured once at package initialization. If the environment
// is invalid, Gen returns InvalidID and Alloc returns the configuration error.
var DefaultNode = newDefaultNode()

func newDefaultNode() *Node {
	n, err := New()
	if err != nil {
		layout, _ := NewLayout(time.Time{}, 0)
		return &Node{layout: layout, initErr: err}
	}
	return n
}

func Gen() ID                                { return DefaultNode.Gen() }
func MustGen() ID                            { return DefaultNode.MustGen() }
func Alloc(step uint64) (ID, error)          { return DefaultNode.Alloc(step) }
func MustAlloc(step uint64) ID               { return DefaultNode.MustAlloc(step) }
func AllocRange(count uint64) (Range, error) { return DefaultNode.AllocRange(count) }

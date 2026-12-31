package snowflake

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Options apply only to construction so derived masks and sequence state
// cannot be invalidated by reconfiguring a live Node.
type config struct {
	epoch              time.Time
	nodeBits           uint8
	node               uint64
	nodeSet            bool
	globalFlag         bool
	maxVibrationOffset *uint64
}

// Option configures a new Node.
type Option interface{ apply(*config) error }

type optionFunc func(*config)

func (f optionFunc) apply(c *config) error {
	f(c)
	return nil
}

type optionGroup []Option

func (g optionGroup) apply(c *config) error {
	for _, opt := range g {
		if opt == nil {
			return errors.New("snowflake: nil option")
		}
		if err := opt.apply(c); err != nil {
			return err
		}
	}
	return nil
}

func WithEpoch(epoch time.Time) Option {
	return optionFunc(func(c *config) { c.epoch = epoch })
}

// WithGlobalFlag selects the global service namespace. Callers still have to
// ensure that each active generator has an exclusive node number.
func WithGlobalFlag(flag bool) Option {
	return optionFunc(func(c *config) { c.globalFlag = flag })
}

func WithNode(node uint64) Option {
	return optionFunc(func(c *config) { c.node, c.nodeSet = node, true })
}

// WithNodeBits assigns 1 to 20 bits to the node. Zero selects the default of 6.
func WithNodeBits(bits uint8) Option {
	return optionFunc(func(c *config) { c.nodeBits = bits })
}

// WithMaxVibrationOffset cycles the starting sequence from 0 through max,
// inclusive, once per active millisecond. Zero disables rotation. The default
// is 1023 or the largest sequence value, whichever is smaller.
func WithMaxVibrationOffset(max uint64) Option {
	return optionFunc(func(c *config) { c.maxVibrationOffset = &max })
}

func SkipOption() Option { return optionFunc(func(*config) {}) }

// Retain the original fluent builder for users of NewOptions.
type options struct{ opts []Option }

func NewOptions() *options { return new(options) }

func (o *options) Options() []Option { return slices.Clone(o.opts) }

func (o *options) Append(opts ...Option) *options {
	o.opts = append(o.opts, opts...)
	return o
}

func (o *options) Epoch(t time.Time) *options { return o.Append(WithEpoch(t)) }
func (o *options) GlobalFlag(v bool) *options { return o.Append(WithGlobalFlag(v)) }
func (o *options) Node(v uint64) *options     { return o.Append(WithNode(v)) }
func (o *options) NodeBits(v uint8) *options  { return o.Append(WithNodeBits(v)) }

func (o *options) MaxVibrationOffset(max uint64) *options {
	return o.Append(WithMaxVibrationOffset(max))
}

func WithOptions(o *options) Option {
	if o == nil {
		return SkipOption()
	}
	return optionGroup(o.Options())
}

// PrintOptions prints the constructor helpers with an optional package prefix.
func PrintOptions(packageName string) {
	if packageName != "" {
		packageName += "."
	}
	fmt.Printf("opts := []%sOption{ \n", packageName)
	for _, name := range []string{"WithEpoch", "WithGlobalFlag", "WithNode", "WithNodeBits", "WithMaxVibrationOffset"} {
		fmt.Printf("\t%s%s(),\n", packageName, name)
	}
	fmt.Println("}")
}

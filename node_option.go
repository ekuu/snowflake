package snowflake

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Options apply only to construction so derived masks and persisted state
// cannot be invalidated by reconfiguring a live Node.
type config struct {
	storage    Storage
	epoch      time.Time
	nodeBits   uint8
	node       uint64
	nodeSet    bool
	globalFlag bool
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

func WithStorage(storage Storage) Option {
	return optionFunc(func(c *config) { c.storage = storage })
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

func SkipOption() Option { return optionFunc(func(*config) {}) }

// Retain the original fluent builder for users of NewOptions.
type options struct{ opts []Option }

func NewOptions() *options { return new(options) }

func (o *options) Options() []Option { return slices.Clone(o.opts) }

func (o *options) Append(opts ...Option) *options {
	o.opts = append(o.opts, opts...)
	return o
}

func (o *options) Storage(s Storage) *options { return o.Append(WithStorage(s)) }
func (o *options) Epoch(t time.Time) *options { return o.Append(WithEpoch(t)) }
func (o *options) GlobalFlag(v bool) *options { return o.Append(WithGlobalFlag(v)) }
func (o *options) Node(v uint64) *options     { return o.Append(WithNode(v)) }
func (o *options) NodeBits(v uint8) *options  { return o.Append(WithNodeBits(v)) }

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
	for _, name := range []string{"WithStorage", "WithEpoch", "WithGlobalFlag", "WithNode", "WithNodeBits"} {
		fmt.Printf("\t%s%s(),\n", packageName, name)
	}
	fmt.Println("}")
}

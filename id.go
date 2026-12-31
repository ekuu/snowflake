package snowflake

import (
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"
)

const (
	timeBits       uint8 = 41
	globalFlagBits uint8 = 1
	nodeBits       uint8 = 6

	timeShift             = 63 - timeBits
	globalFlagShift       = timeShift - globalFlagBits
	maxTimestamp    int64 = (1 << timeBits) - 1
)

func calcMax(bits uint8) uint64 {
	return (uint64(1) << bits) - 1
}

// Layout 描述 ID 的纪元及节点、序列号的位宽。零值使用默认布局。
type Layout struct {
	epoch    time.Time
	nodeBits uint8
	stepBits uint8
}

// NewLayout 创建无需启动发号器即可解析 ID 的布局。
// 零值纪元默认为本地时间 2019 年 1 月 1 日零点。bits 为 0 时使用 6 位节点号。
func NewLayout(epoch time.Time, bits uint8) (Layout, error) {
	if epoch.IsZero() {
		epoch = time.Date(2019, time.January, 1, 0, 0, 0, 0, time.Local)
	}
	if bits == 0 {
		bits = nodeBits
	}
	// 至少保留一位序列号，在无符号减法前检查位宽。
	if bits >= globalFlagShift {
		return Layout{}, fmt.Errorf("node bits must be between 1 and %d, got %d", globalFlagShift-1, bits)
	}
	return Layout{epoch: epoch, nodeBits: bits, stepBits: globalFlagShift - bits}, nil
}

// Parts 是按生成时布局解码得到的各字段。Time 为逻辑时间。
type Parts struct {
	Time     time.Time
	Global   bool
	Node     uint64
	Sequence uint64
}

// Parse 使用与生成时相同的纪元和位宽解析 id。
func (l Layout) Parse(id ID) Parts {
	if l.nodeBits == 0 {
		l, _ = NewLayout(time.Time{}, 0)
	}
	return Parts{
		Time:     l.timeOf(id),
		Global:   id.IsGlobal(nil),
		Node:     l.nodeOf(id),
		Sequence: l.sequenceOf(id),
	}
}

func (l Layout) timeOf(id ID) time.Time {
	return l.epoch.Add(time.Duration(id.Timestamp()) * time.Millisecond)
}

func (l Layout) nodeOf(id ID) uint64 {
	return (id.Uint64() >> l.stepBits) & calcMax(l.nodeBits)
}

func (l Layout) sequenceOf(id ID) uint64 {
	return id.Uint64() & calcMax(l.stepBits)
}

// ID 从高到低依次为 1 位保留位、41 位相对毫秒数、1 位全局标记，
// 以及共用剩余 21 位的节点号和序列号。
type ID uint64

// Uint64 返回 ID 的数值。
func (i ID) Uint64() uint64 {
	return uint64(i)
}

// String 返回 ID 的十进制字符串。
func (i ID) String() string {
	return strconv.FormatUint(uint64(i), 10)
}

func (i ID) bytes() [8]byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(i))
	return b
}

// Hex 返回定长 16 位小写十六进制字符串。
func (i ID) Hex() string {
	b := i.bytes()
	return hex.EncodeToString(b[:])
}

var (
	base32Hex      = base32.HexEncoding.WithPadding(base32.NoPadding)
	base32HexLower = base32.NewEncoding("0123456789abcdefghijklmnopqrstuv").WithPadding(base32.NoPadding)
)

// Base32 返回不带填充的大写 Base32hex 编码。
func (i ID) Base32() string {
	b := i.bytes()
	return base32Hex.EncodeToString(b[:])
}

// Base32Lower 返回不带填充的小写 Base32hex 编码。
func (i ID) Base32Lower() string {
	b := i.bytes()
	return base32HexLower.EncodeToString(b[:])
}

// Timestamp 返回从生成器纪元开始的相对毫秒数。
func (i ID) Timestamp() int64 {
	return int64(i>>timeShift) & maxTimestamp
}

// UnixMilli 返回逻辑时间的 Unix 毫秒数。相对毫秒数请使用 Timestamp。
func (i ID) UnixMilli(n *Node) int64 {
	return i.Time(n).UnixMilli()
}

// Time 按 n 的纪元还原 ID 的逻辑时间。
func (i ID) Time(n *Node) time.Time {
	return n.Layout().timeOf(i)
}

// IsGlobal 返回全局标记。该位位置固定，保留参数以兼容既有调用。
func (i ID) IsGlobal(_ *Node) bool {
	return i&(1<<globalFlagShift) != 0
}

// Node 按 n 的布局返回节点号。
func (i ID) Node(n *Node) uint64 {
	return n.Layout().nodeOf(i)
}

// Step 按 n 的布局返回序列号。
func (i ID) Step(n *Node) uint64 {
	return n.Layout().sequenceOf(i)
}

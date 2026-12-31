package snowflake

import (
	"encoding/base32"
	"encoding/binary"
	"testing"
	"time"
)

func TestIDEncoding(t *testing.T) {
	// 保持旧版本示例中的十进制、十六进制和 Base32hex 编码。
	b, err := base32.HexEncoding.WithPadding(base32.NoPadding).DecodeString("110PE9OAK2004")
	if err != nil {
		t.Fatal(err)
	}
	id := ID(binary.BigEndian.Uint64(b))
	if id.Uint64() != 594922819727425538 || id.String() != "594922819727425538" || id.Hex() != "084197270aa08002" {
		t.Fatalf("unexpected value %d, decimal %s, hex %s", id.Uint64(), id.String(), id.Hex())
	}
	if id.Base32Lower() != "110pe9oak2004" || id.Base32() != "110PE9OAK2004" {
		t.Fatalf("unexpected base32 %s / %s", id.Base32Lower(), id.Base32())
	}
	if ID(0).Hex() != "0000000000000000" || ID(0).Base32() != "0000000000000" {
		t.Fatal("leading zeroes were lost")
	}
}

func TestDefaultLayout(t *testing.T) {
	layout, err := NewLayout(time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	const id ID = 594922819727425538
	const ms = 141840653354
	epoch := time.Date(2019, time.January, 1, 0, 0, 0, 0, time.Local)
	want := Parts{Time: epoch.Add(ms * time.Millisecond), Global: true, Node: 1, Sequence: 2}
	for _, l := range []Layout{{}, layout} {
		if got := l.Parse(id); got != want {
			t.Errorf("Parse() = %+v, want %+v", got, want)
		}
	}
	if id.Timestamp() != ms {
		t.Errorf("timestamp = %d", id.Timestamp())
	}
}

func TestIDCustomLayout(t *testing.T) {
	epoch := time.Date(2020, 1, 2, 3, 4, 5, 678900000, time.FixedZone("UTC+8", 8*3600))
	layout, err := NewLayout(epoch, 10)
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{layout: layout}
	const id ID = (1000 << 22) | (999 << 11) | 123
	want := Parts{Time: epoch.Add(time.Second), Node: 999, Sequence: 123}
	if got := layout.Parse(id); got != want {
		t.Errorf("Parse() = %+v, want %+v", got, want)
	}
	if id.Timestamp() != 1000 || id.UnixMilli(n) != want.Time.UnixMilli() || id.Time(n) != want.Time {
		t.Errorf("relative=%d unix=%d time=%v", id.Timestamp(), id.UnixMilli(n), id.Time(n))
	}
	if id.IsGlobal(n) || id.Node(n) != 999 || id.Step(n) != 123 {
		t.Errorf("global=%v node=%d step=%d", id.IsGlobal(n), id.Node(n), id.Step(n))
	}
}

func TestLayoutBounds(t *testing.T) {
	for _, bits := range []uint8{21, 22, 255} {
		if _, err := NewLayout(time.Time{}, bits); err == nil {
			t.Errorf("accepted bits=%d", bits)
		}
	}
	epoch := time.Unix(0, 0)
	for _, bits := range []uint8{1, 20} {
		l, err := NewLayout(epoch, bits)
		if err != nil {
			t.Fatal(err)
		}
		got := l.Parse(ID(1<<63 - 1))
		if got.Node != (1<<bits)-1 || got.Sequence != (1<<(21-bits))-1 || !got.Global || got.Time.UnixMilli() != maxTimestamp {
			t.Errorf("bits=%d parts=%+v", bits, got)
		}
	}
}

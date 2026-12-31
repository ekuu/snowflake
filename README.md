# snowflake

纯内存的 Go Snowflake 发号器，支持单个发号、批量分配连续区间和离线解析。需要 Go 1.21 或更高版本，无第三方依赖。

同一个 `*Node` 支持并发调用。有效 ID 按该节点的分配顺序严格递增。不同节点之间没有全局顺序，**进程重启后不会恢复之前的发号状态**。

## 安装

在项目的 Go 模块目录中执行以下命令，安装 `master` 分支上的最新代码。`v0.0.1` 尚未提供下文使用的 `AllocRange` 和 `NewLayout` 接口。

```sh
go get github.com/ekuu/snowflake@master
```

## 快速开始

将下面的程序保存为 `main.go`，运行 `go run .`。先用 `New` 校验节点配置，再用 `id := n.Gen()` 获取单个 ID。

```go
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/ekuu/snowflake"
)

func main() {
	n, err := snowflake.New(
		snowflake.WithNode(3),
	snowflake.WithMaxVibrationOffset(7),
		snowflake.WithEpoch(time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)),
	)
	if err != nil {
		log.Fatal(err)
	}

	id := n.Gen()
	if id == snowflake.InvalidID {
		log.Print("节点已无法生成有效 ID")
		return
	}
	fmt.Println(id, id.Time(n), id.Node(n), id.Step(n))

	batch, err := n.AllocRange(3)
	if err != nil {
		log.Fatal(err)
	}
	for current := batch.Start; current <= batch.End; current++ {
		fmt.Println(current)
	}
}
```

每个进程应复用同一个发号器。不要复制已使用的 `Node`，也不要让多个发号器同时使用同一组标记和节点号。

### 选择发号接口

| 调用 | 返回值 | 适用场景 |
| --- | --- | --- |
| `n.Gen()` | `ID` | 获取单个 ID，不返回错误，也不会 panic |
| `n.Alloc(count)` | `(ID, error)` | 需要一批连续 ID 的末值，或通过 `Alloc(1)` 获取具体错误 |
| `n.AllocRange(count)` | `(Range, error)` | 直接使用包含首尾的 `Start` 和 `End` |

**`snowflake.InvalidID` 的值为 0，不能作为业务 ID 使用。** 41 位时间戳耗尽或节点未正确初始化时，`Gen()` 返回这个值。序列号可以为 0，请用 `id == snowflake.InvalidID` 判断整个 ID 是否有效。批量接口在时间戳耗尽时返回 `ErrTimestampOverflow`，申请数量为 0 或超出单批上限时也会返回错误。

包级 `snowflake.Gen()` 同样只返回 `ID`。它与包级 `Alloc`、`AllocRange` 共享 `DefaultNode`。默认节点的环境变量无效时，`Gen()` 返回 `InvalidID`，`Alloc(1)` 返回配置错误。建议应用启动时用 `New` 显式校验配置。保留的 `MustNew`、`MustGen` 和 `MustAlloc` 方法仍会在出错时 panic。

## ID 布局与节点配置

从最高位到最低位，默认布局如下。

| 字段 | 位数 | 含义 |
| --- | ---: | --- |
| 保留位 | 1 | 恒为 0，生成的 ID 可放入有符号 64 位整数 |
| 时间 | 41 | 从纪元起算的逻辑毫秒数，约覆盖 69.7 年 |
| 全局标记 | 1 | `WithGlobalFlag(true)` 置位，默认关闭 |
| 节点号 | 6 | 默认 0 到 63 |
| 序列号 | 15 | 取值 0～32767，每个发号毫秒的起点可轮换 |

`WithNodeBits(b)` 将 21 位分给节点号和序列号。`b` 取 1 到 20，传 0 选择默认的 6 位。节点数上限为 `2^b`，单批上限为 `2^(21-b)`。

| 节点位数 | 可用节点数 | 每个节点的单批上限 |
| ---: | ---: | ---: |
| 6 | 64 | 32,768 |
| 10 | 1,024 | 2,048 |
| 16 | 65,536 | 32 |
| 20 | 1,048,576 | 2 |

- **节点号**按 `WithNode`、环境变量 `SNOWFLAKE_NODE_ID`、默认值 0 的顺序确定。显式传入 `WithNode(0)` 也会覆盖环境变量。
- **纪元**默认为本地时间 2019-01-01 零点。跨时区的新部署建议像示例一样显式指定 UTC。已有部署应沿用原纪元对应的绝对时刻。
- **多实例部署**需要统一纪元和节点位宽，并为每个活跃实例分配独占节点号。全局标记只区分两组 ID，不会自动分配或续租节点号。节点号的分配与复用由调用方负责。

## 序列号与循环偏移

`WithMaxVibrationOffset(m)` 控制每个有请求的毫秒内第一个序列号的起点。第一次从 0 开始。每次进入新的发号毫秒，起点加 1，经过 `m` 后回到 0。空闲的毫秒不计入轮次，同一毫秒内只递增序列号。

- 省略此项时，上限为 `min(1023, 2^序列号位数 - 1)`。默认布局的起点依次是 0、1、…、1023、0。
- `WithMaxVibrationOffset(0)` 关闭轮换，每个发号毫秒都从 0 开始。显式配置超过序列号最大值时，`New` 返回错误。
- 快速开始中的 `WithMaxVibrationOffset(7)` 让起点在 0 到 7 之间循环。使用 `id % 8` 分片、每个活跃毫秒只生成一个 ID 时，连续八轮刚好覆盖八个分片。实际请求量变化时，各分片的数量可能不同。

| 相对时间 | 申请数量 | 实际序列号 | 下一毫秒的预定起点 |
| ---: | ---: | --- | ---: |
| 1000 ms | 2 | 0、1 | 1 |
| 1000 ms | 2 | 2、3 | 1 |
| 1005 ms | 1 | 1 | 2 |
| 1006 ms | 3 | 2、3、4 | 3 |

偏移会减少当前毫秒的剩余容量。为保持连续区间，新毫秒的首批申请从 `min(预定起点, 单批上限 - 申请数量)` 开始。例如，默认布局下申请 32,768 个 ID 时，整批占用 0～32,767，下一轮仍按原计划推进。只要当前毫秒已经发过 ID，就不会再向下调整起点。

唯一例外是相对时间为 0、节点号为 0 且全局标记关闭时，序列号 0 会让整个 ID 也等于 0。此时保留该值，从 1 开始，满批请求等到下一毫秒。

## 离线解析与编码

ID 本身不记录纪元或节点位宽。已持有发号器时，可以调用 `n.Layout().Parse(id)`。离线解析历史数据时，使用生成时的配置构造 `Layout` 即可。

```go
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/ekuu/snowflake"
)

func main() {
	epoch := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	layout, err := snowflake.NewLayout(epoch, 6)
	if err != nil {
		log.Fatal(err)
	}
	id := snowflake.ID(594922819727425538)
	p := layout.Parse(id)
	fmt.Println(p.Time.Format(time.RFC3339Nano), p.Global, p.Node, p.Sequence)
	fmt.Println(id.String(), id.Hex(), id.Base32Lower())
}
```

预期输出为逻辑时间、全局标记、节点号、序列号，以及同一个 ID 的三种编码。

```text
2023-06-30T16:10:53.354Z true 1 2
594922819727425538 084197270aa08002 110pe9oak2004
```

`Base32()` 和 `Base32Lower()` 使用无填充的 Base32hex。通过 JSON 将 ID 传给 JavaScript 时，建议发送 `id.String()` 的十进制字符串，避免大整数精度损失。

## 时钟、并发与重启

初始化时，发号器用当前时间确定相对纪元的偏移。后续调用使用 Go 的单调时钟计算经过的时间，系统时间回拨不会让已运行的节点重新发放较早的 ID。

单个和批量请求共享序列号。每批 ID 必须连续且属于同一毫秒。若当前毫秒只剩两个序列号，而请求需要三个，调用会释放锁并等待下一毫秒。其他小请求仍能使用剩余序列号。不同批次之间可能有空号。

发号器不写文件、不访问网络，也不在后台续期。**同一节点号在快速重启或系统时间回拨后可能产生重复 ID。** 重新使用节点号之前，请确保旧实例已停止，且新实例的相对时间严格大于旧实例最后发出的时间戳。无法确认时，应分配从未使用过的节点号。

## 从旧版升级

1. 将 `id, err := n.Gen()` 改为 `id := n.Gen()`。包级 `snowflake.Gen()` 同样改为单返回值。需要详细错误时可使用 `n.Alloc(1)`。
2. 移除 `storage/file` 导入和 `WithStorage` 配置。新版不再读取旧状态文件。迁移时先停止旧实例，保持纪元、位宽和标记不变。若旧版已预留未来时间段，应等相对时间超过原预留上界再复用该节点号。回退旧版时也要确认其状态没有落后于新实例已发放的 ID。
3. ID 的位布局和编码保持不变。`UnixMilli(n)` 返回 Unix 毫秒数，`Timestamp()` 返回相对纪元的毫秒数。节点配置在 `New(opts...)` 时确定。
4. 序列号从 0 开始并默认轮换。若调用方曾用 `id.Step(n) == 0` 判断无效 ID，请改为 `id == snowflake.InvalidID`。

## 开发验证

```sh
go test ./...
go vet ./...
go test -race ./...
go test -bench=BenchmarkGen -benchmem .
```

`-race` 需要支持竞态检测的平台和可用的 C 编译器。`BenchmarkGen` 测量单节点发号开销。

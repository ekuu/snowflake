# snowflake

用 Go 生成按时间排序的 64 位 ID。支持单个发号、批量分配连续区间和离线解析。使用 Go 1.21 或更高版本，无第三方依赖。

同一个 `*Node` 可以被多个 goroutine 并发调用。ID 按该节点的分配顺序严格递增，跨节点不保证全局顺序。需要在进程重启或时钟回拨后继续使用同一个节点号时，请启用持久化。

## 安装

在使用方的 Go 模块目录中执行以下命令。修复分支合入默认分支前，`@latest` 可能仍指向旧版。

```sh
go get github.com/ekuu/snowflake@codex/snowflake-uniqueness
```

## 快速开始

下面的程序用节点 3 生成一个 ID，再一次性分配三个连续 ID。将代码保存为 `main.go`，执行 `go run .`。再次运行时保留当前目录中的 `node-3.time` 和 `node-3.time.lock`。

```go
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/ekuu/snowflake"
	"github.com/ekuu/snowflake/storage/file"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	store, err := file.NewStorage("node-3.time")
	if err != nil {
		return err
	}
	defer store.Close()

	n, err := snowflake.New(
		snowflake.WithNode(3),
		snowflake.WithEpoch(time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)),
		snowflake.WithStorage(store),
	)
	if err != nil {
		return err
	}

	id, err := n.Gen()
	if err != nil {
		return err
	}
	fmt.Println(id, id.Time(n), id.Node(n), id.Step(n))

	batch, err := n.AllocRange(3)
	if err != nil {
		return err
	}
	for current := batch.Start; current <= batch.End; current++ {
		fmt.Println(current)
	}
	return nil
}
```

每个进程应复用同一个发号器。不要复制已使用的 `Node`，也不要让多个发号器同时使用同一组标记和节点号。

### 选择发号接口

| 调用 | 返回值 | 适用场景 |
| --- | --- | --- |
| `n.Gen()` | `(ID, error)` | 生成一个 ID |
| `n.Alloc(count)` | `(ID, error)` | 只需要这一批的最后一个 ID |
| `n.AllocRange(count)` | `(Range, error)` | 直接使用包含首尾的 `Start` 和 `End` |

同一批 ID 连续且位于同一逻辑毫秒内。若本毫秒只剩两个序列号，而调用方申请三个，整批会从下一逻辑毫秒的序列号 1 开始。**不同批次之间可能有空号。** 数量为 0 或超过单批上限时，调用返回错误。

包级 `snowflake.Gen()`、`Alloc()` 和 `AllocRange()` 使用未启用持久化的 `DefaultNode`。`MustNew`、`MustGen` 和 `MustAlloc` 遇错会 panic。需要处理配置或存储故障时，请使用返回 `error` 的接口。

## ID 布局与节点配置

从最高位到最低位，默认布局如下。

| 字段 | 位数 | 含义 |
| --- | ---: | --- |
| 保留位 | 1 | 恒为 0，生成的 ID 可放入有符号 64 位整数 |
| 时间 | 41 | 从纪元起算的逻辑毫秒数，约覆盖 69.7 年 |
| 全局标记 | 1 | `WithGlobalFlag(true)` 置位，默认关闭 |
| 节点号 | 6 | 默认 0 到 63 |
| 序列号 | 15 | 每个逻辑毫秒从 1 开始，默认上限 32767 |

`WithNodeBits(b)` 将 21 位分给节点号和序列号。`b` 取 1 到 20，传 0 选择默认的 6 位。节点数上限为 `2^b`，单批上限为 `2^(21-b) - 1`。

| 节点位数 | 可用节点数 | 每个节点的单批上限 |
| ---: | ---: | ---: |
| 6 | 64 | 32,767 |
| 10 | 1,024 | 2,047 |
| 16 | 65,536 | 31 |
| 20 | 1,048,576 | 1 |

- **节点号**按 `WithNode`、环境变量 `SNOWFLAKE_NODE_ID`、默认值 0 的顺序确定。显式传入 `WithNode(0)` 也会覆盖环境变量。
- **纪元**默认为本地时间 2019-01-01 零点。跨时区的新部署建议像示例一样显式指定 UTC。已有部署应沿用原纪元对应的绝对时刻。
- **多实例部署**需要统一纪元和节点位宽，并为每个活跃实例分配独占节点号。全局标记只区分两组 ID，不会自动分配或续租节点号。跨主机复用节点号时需保证旧实例已停写，并移交对应的持久化状态。

## 离线解析与编码

ID 本身不记录纪元或节点位宽。已持有发号器时，可以调用 `n.Layout().Parse(id)`。离线解析历史数据时，使用生成时的配置构造 `Layout` 即可，无需打开状态文件。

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

## 持久化与恢复

启用 `WithStorage` 后，节点在首次发号时先持久化一段逻辑时间的上界。每段预留 100 个毫秒，接近 41 位时间上限时缩短。超出预留区间前必须成功写入新上界。保存失败时本次请求不返回 ID，也不推进序列号。

例如，节点从相对时间 1000 ms 开始发号并保存上界 1099 ms。如果进程在 1005 ms 退出，重启时系统时钟回拨到了 998 ms，新节点就从 1100 ms 开始。如果重启时已经到 1200 ms，则直接从 1200 ms 开始。未用完的区间会被跳过。

运行中时钟回拨时，节点沿用已有逻辑时间。序列号耗尽时会借用下一毫秒。因此，短时间内频繁重启或大量发号可能使 ID 中的时间领先于系统时间。请单独记录需要精确审计的业务事件时间。

### 文件存储与异常处理

`file.NewStorage(path)` 在 Windows、Linux、macOS、DragonFly BSD、FreeBSD、NetBSD 和 OpenBSD 上支持文件排他锁。它将十进制上界写入同目录临时文件，同步后替换原文件。新文件从 0 初始化。

每份存储只交给一个活跃的 `Node`，停止发号后调用 `Close()`。状态文件应放在重启后仍可访问的持久卷，进程需要有同目录创建和替换文件的权限。自定义 `Storage` 的 `Get` 应返回已预留的最大相对毫秒值，`Save` 成功返回前应保证上界已持久化。

| 现象 | 处理方式 |
| --- | --- |
| 无法锁定状态文件 | 检查是否有旧进程仍持有锁。不要手动删除 `.lock` 文件 |
| 已有文件为空、损坏或丢失 | 停止发号并核对历史 ID。无法确认可靠上界时，改用从未使用过的节点号 |
| 保存上界失败 | 排查磁盘空间、权限和文件系统故障，恢复后重试。不要绕过存储继续发号 |
| `ErrTimestampOverflow` | 41 位逻辑时间已耗尽。停止使用当前布局，并规划与历史 ID 隔离的新空间 |

## 从旧版升级

1. 停止旧发号器。旧版可能漏记借用的毫秒，升级前应确认物理时间已超过该节点发出的最大逻辑时间，或切换到从未使用的节点号。不要混跑新旧写入进程。
2. 保留原 ID 编码、十进制状态文件、纪元、位宽和标记。`UnixMilli(n)` 现在返回 Unix 毫秒数，原先的相对毫秒值改用 `Timestamp()` 获取。
3. `Node.SetOptions` 已移除。用 `New(opts...)` 在构造时确定配置。原有 `NewOptions` 和 `WithOptions` 仍可用。
4. 如需回退旧版，先停写并等待物理时钟超过已预留的时间上界。恢复过期的状态文件可能导致重号。

## 开发验证

```sh
go test ./...
go vet ./...
go test -race ./...
go test -bench=BenchmarkGen -benchmem .
```

`-race` 需要支持竞态检测的平台和可用的 C 编译器。`BenchmarkGen` 测量未启用持久化时的单节点发号开销。

# alcove-core：证明与模型的运行方法

所有命令都在仓库根目录 `precinct-alcove/` 下执行（除非另行注明）。

## TLA+ / TLC（状态机与并发）

| 规格 | 配置 | 检查内容 | 期望结果 |
|---|---|---|---|
| `RuntimeManager.tla` | `RuntimeManager.cfg` | InvOneAlive、InvNoStoppingReturned、InvStopPost、AllReturn | InvNoStoppingReturned 被违反（深度 9）→ CEX-RT-2 |
| `RuntimeManager.tla` | `RuntimeManager_stop.cfg` | 只查 InvStopPost | 被违反（深度 12）→ CEX-RT-1 |
| `RuntimeManager.tla` | `RuntimeManager_onealive.cfg` | 只查 InvOneAlive | 被违反（深度 10）；仅模型反例，真实代码未复现（INV-RT-8） |
| `RuntimeManager.tla` | `RuntimeManager_live.cfg` | 只查 AllReturn（活性：每个 Ensure/Stop 都返回） | 通过：4,161,175 个状态、1,238,913 个不同状态，约 1 分 22 秒（INV-RT-9） |
| `SidecarLifecycle.tla` | `SidecarLifecycle.cfg` | InvQuietConsistent、InvQuietStopped | InvQuietConsistent 被违反 → CEX-SC-1（卡在 starting） |
| `SidecarLifecycle.tla` | `SidecarLifecycle_running.cfg` | InvQuietNotRunningAfterStop | 被违反 → CEX-SC-2（Stop 之后 running） |

```sh
cd invariants/proofs/alcove-core
java -XX:+UseParallelGC -cp /home/user/tools/tla2tools.jar tlc2.TLC -workers 4 -config RuntimeManager_live.cfg RuntimeManager.tla
# 其余配置同理；跑完删除 TLC 生成的 states/ 与 *_TTrace_*
```

两份 .tla 都是 PlusCal 写成、已用 `java -cp tla2tools.jar pcal.trans -nocfg X.tla` 翻译；文件头注释写明了
模型变量与 `internal/runtime/manager.go`、`internal/plugins/sidecar/manager.go` 中字段和临界区的对应关系，
以及抽象掉的部分。每个模型反例都已回到真实代码复现（见下文 gdb 与各包 `*_invariant_cex_test.go`），
InvOneAlive 除外（窗口太窄，未复现，不计为反例）。

## gdb 固定调度（真实代码，CEX-SC-1 / CEX-SC-2）

```sh
INV_GDB=1 invariants/proofs/alcove-core/gdb/run.sh stuck_starting      # 修复前 FAIL：state is "starting"；修复后 PASS
INV_GDB=1 invariants/proofs/alcove-core/gdb/run.sh running_after_stop  # 修复前 FAIL：state is "running" with pid 0；修复后 PASS
```

`run.sh` 以 `-gcflags='all=-N -l'` 编译 sidecar 的测试二进制，在 gdb non-stop 模式下把
`(*plugin).launch` 的 goroutine 停在设置 Starting 之前（修复前 `manager.go:203`，修复后 `:205`）或判定成功并解锁之后
（修复前 `:235`，在 setState(Running) 之前；修复后 Running 已在判定的锁内设置，取解锁后最近的 `:243`），
让 Stop 在窗口内跑完，再放行。确定性调度。修复（fix-A）之后两个调度都 PASS：Stop 之后状态为 stopped，可以再次 Start。
需要 gdb（/usr/bin/gdb）。改动 manager.go 时要同步 .gdb 里的行号。

## Z3（python3 -I）

```sh
python3 -I invariants/proofs/alcove-core/hostipc_protocol_z3.py  # INV-HI-3：5 个 PROVEN + 1 个说明前提必要的 COUNTEREXAMPLE，退出码 0
python3 -I invariants/proofs/alcove-core/settings_ns_z3.py       # INV-SC-5：4 个 PROVEN，退出码 0
```

## 穷举证明（Go，真实代码）

```sh
INV_COMPARE_LEN=5 go test -count=1 -run TestInvCompareIsTotalPreorder -timeout 30m ./internal/update/
```

经 `go:linkname` 直接调用 mygo 的 `internal/update.Compare`；字母表 `{0,1,9,a,.,-,+,v}` 上长度 ≤5 的全部
37,449 个字符串、1,402,427,601 对，约 4 分钟（INV-UPD-1）。默认 `go test` 只跑 L=4（4,681 个串，数秒）。

## 反例测试

```sh
go test -race -tags invariants_cex -run TestCex -v ./internal/runtime/ ./internal/jsonrpc/ ./internal/hostipc/ \
  ./internal/plugins/... ./internal/update/ ./internal/diag/
```

修复之后，已修好的反例测试移到同包的 `*_invariant_fixed_test.go`（不带 tag，`go test ./...` 就跑，应当通过）；
仍带 `invariants_cex` tag 的只剩没修的（目前是 `internal/update` 的 CEX-UPD-1、CEX-UPD-2，见清单），它们按设计失败。
pkg 的 semver 差分测试与反例需要 node 与 node-semver（默认 `/opt/node22/bin/node`、
`/opt/node-tools/node_modules`，可用 `INV_NODE`、`INV_NODE_PATH` 改），缺失时跳过。

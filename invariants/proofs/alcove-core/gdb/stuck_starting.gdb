# CEX-SC-1：把 Start 的 goroutine 冻结在 launch 设置 Starting 之前（修复前 manager.go:203，
# 修复后 :205 的 setStateFor(gen, Starting)），其它线程照常运行（non-stop），测试 goroutine
# 在此期间跑完 Stop；1 s 后放行。修复后期望 PASS（状态 stopped，可以再次 Start）。
set pagination off
set confirm off
set non-stop on
handle SIGURG nostop noprint pass
handle SIGPIPE nostop noprint pass
set environment INV_GDB=1
break internal/plugins/sidecar/manager.go:205
ignore 1 1
run -test.run '^TestCexSidecarStuckStartingSched$' -test.v -test.count=1
# non-stop 批处理下 run 在断点命中（被冻结的那个线程停下）时返回；其余线程继续运行。
shell sleep 1
delete 1
continue -a
shell sleep 6
quit

# CEX-SC-2：冻结在 launch 判定成功、解锁之后、setState(Running) 之前（manager.go:235）。
set pagination off
set confirm off
set non-stop on
handle SIGURG nostop noprint pass
handle SIGPIPE nostop noprint pass
set environment INV_GDB=1
break internal/plugins/sidecar/manager.go:235
run -test.run '^TestCexSidecarRunningAfterStopSched$' -test.v -test.count=1
# non-stop 批处理下 run 在断点命中（被冻结的那个线程停下）时返回；其余线程继续运行。
shell sleep 3
delete 1
continue -a
shell sleep 6
quit

"""Z3：readRawFrame 的长度检查（internal/mesh/crypto/e2ee.go:567-569）

    n := binary.BigEndian.Uint32(hdr[:])      // uint32
    if int(n) > maxLen { reject }
    buf := make([]byte, n)

不变量 INV-C7：被接受的帧满足 0 <= n <= maxLen（因此分配量 <= maxLen）。
模型：Go 的 int(uint32) 在 64 位平台是零扩展，在 32 位平台是按位重解释（有符号）。
maxLen 取实际用到的三个常量；同时对任意 0 <= maxLen < 2^31 证明。
运行：python3 -I frame_len.py
"""
from z3 import BitVec, BitVecVal, ZeroExt, Solver, And, ULE, UGT, unsat, sat

def check(width):
    n = BitVec('n', 32)
    maxLen = BitVec('maxLen', width)
    if width == 64:
        intn = ZeroExt(32, n)          # int(n) on 64-bit
    else:
        intn = n                        # int(n) on 32-bit: same bits, signed
    accepted = intn <= maxLen           # Go 比较是有符号的: !(int(n) > maxLen)
    s = Solver()
    # maxLen 是正的小常量（64KiB / 16MiB 等），这里取一切 0 <= maxLen < 2^31
    s.add(maxLen >= 0, maxLen < 2**31 if width == 64 else ULE(maxLen, BitVecVal(2**31 - 1, 32)))
    # 反面：被接受但实际长度（无符号）超过 maxLen
    real_n = ZeroExt(32, n) if width == 64 else ZeroExt(32, n)
    max64 = maxLen if width == 64 else ZeroExt(32, maxLen)
    s.add(accepted, UGT(real_n, max64))
    r = s.check()
    return r, (s.model() if r == sat else None)

r64, _ = check(64)
print("64-bit int:", "PROVED (no accepted frame exceeds maxLen)" if r64 == unsat else f"COUNTEREXAMPLE {r64}")
assert r64 == unsat
r32, m = check(32)
print("32-bit int:", "PROVED" if r32 == unsat else f"COUNTEREXAMPLE n={m.eval(BitVec('n',32)).as_long():#x}, maxLen={m.eval(BitVec('maxLen',32)).as_long()}")
assert r32 == sat

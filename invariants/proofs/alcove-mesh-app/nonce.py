"""Z3：SecureConn 数据帧 nonce = salt(4B) || BE64(seq)（internal/mesh/crypto/e2ee.go:500-503, 531-534）

INV-C8 (a) 同一方向（同一 key、同一 salt）上 nonce 单射于 seq：seq1 != seq2 ⇒ nonce1 != nonce2。
     (b) 握手 AEAD 用 salt=0、seq∈{1,2}；应用层 AEAD 的 key 由不同 HKDF info 派生，与握手 key 不同，
         不需要 nonce 隔离（此条不由 Z3 证明，见清单说明）。
     (c) seq 是 uint64，每帧至少 16 字节 tag，回绕需要 >= 2^64 帧，不可达（算术说明）。
结合 TestInv_WriteSeqAdvancesPerFrame（真实代码：第 i 帧恰用 seq=i）得到“成功写出的帧 nonce 两两不同”；
写失败时 seq 不前进 → CEX-C1。
运行：python3 -I nonce.py
"""
from z3 import BitVec, Concat, Solver, unsat

salt = BitVec('salt', 32)
a, b = BitVec('a', 64), BitVec('b', 64)
s = Solver()
s.add(a != b, Concat(salt, a) == Concat(salt, b))
r = s.check()
print('(a) nonce injective in seq:', 'PROVED' if r == unsat else r)
assert r == unsat

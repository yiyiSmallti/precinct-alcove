"""Z3：AccountKeyFor / claimPayload 的拼接编码是否单射（internal/mesh/auth/auth.go:117-126, 173-176）

AccountKeyFor = sha256("alcove-account-v1:" + P + "|" + I + "|" + S)（P/I/S 已规范化）。
假设 SHA-256 无碰撞，AccountKey 单射 ⇔ 拼接 P|I|S 单射。
(1) 一般情况：求 (P,I,S) != (P',I',S') 但拼接相等 —— 期望 SAT（反例，对应 CEX-A1/A2）。
(2) 若 I、S（以及 P）都不含 '|'：证明拼接单射 —— 期望 UNSAT（已证明，作为修复条件）。
运行：python3 -I account_key.py
"""
from z3 import String, StringVal, Concat, Contains, Solver, Or, Not, And, sat, unsat, set_param

set_param('timeout', 60000)
P, I, S, P2, I2, S2 = (String(x) for x in ['P', 'I', 'S', 'P2', 'I2', 'S2'])
bar = StringVal('|')
enc = lambda p, i, s: Concat(p, bar, i, bar, s)

s1 = Solver()
s1.add(enc(P, I, S) == enc(P2, I2, S2), Or(P != P2, I != I2, S != S2))
s1.add(P == StringVal('oidc'), P2 == StringVal('oidc'))
r1 = s1.check()
print('(1) general:', r1, s1.model() if r1 == sat else '')
assert r1 == sat

s2 = Solver()
for v in (P, I, S, P2, I2, S2):
    s2.add(Not(Contains(v, bar)))
s2.add(enc(P, I, S) == enc(P2, I2, S2), Or(P != P2, I != I2, S != S2))
r2 = s2.check()
print('(2) no "|" in fields:', 'PROVED injective' if r2 == unsat else r2)
assert r2 == unsat

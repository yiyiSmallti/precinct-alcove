# INV-SC-5 的证明：插件设置命名空间（internal/plugins/sidecar/api.go:810-823 mayUse）
#   ns 属于 policy（ns == "policy" 或以 "policy/" 开头）→ 只走策略分支，名字不起作用；
#   否则 ns == name 或以 name + "/" 开头 → 放行。
# 插件名受 pkg.nameRe 约束（internal/plugins/pkg/pkg.go:462）：
#   ^(?:@[A-Za-z0-9][A-Za-z0-9._-]*/)?[A-Za-z0-9][A-Za-z0-9._-]*$
# 证明：任意两个不同的合法插件名，按名字可用的非 policy 命名空间不相交；
#       名为 "policy" 的插件不因名字获得 policy 命名空间的写权限（分支顺序，见 P3）。
# 模型对应：own(n, ns) 逐字对应 mayUse 第二个 case；nameRe 用 Z3 正则逐字翻译
#（字符类展开为 Range/Union）。存储层（settings.go:26）以 sha256(ns) 为文件名，大小写敏感，
# 不引入额外碰撞（sha256 抗碰撞为假设）。
# 运行：python3 -I settings_ns_z3.py   （期望：全部 PROVEN）
from z3 import *

alnum = Union(Range("A", "Z"), Range("a", "z"), Range("0", "9"))
tail = Union(alnum, Re("."), Re("_"), Re("-"))
seg = Concat(alnum, Star(tail))
nameRe = Concat(Option(Concat(Re("@"), seg, Re("/"))), seg)

n1, n2, ns = Strings("n1 n2 ns")
slash = StringVal("/")
def own(n, s):
    return Or(s == n, PrefixOf(Concat(n, slash), s))
policy = StringVal("policy")
isPolicy = Or(ns == policy, PrefixOf(Concat(policy, slash), ns))

def check(title, premises, goal):
    s = Solver()
    s.set("timeout", 120000)
    s.add(*premises)
    s.add(Not(goal))
    r = s.check()
    if r == unsat:
        print("PROVEN:", title)
        return True
    if r == sat:
        mo = s.model()
        print("COUNTEREXAMPLE:", title, {str(v): mo.eval(v, model_completion=True) for v in (n1, n2, ns)})
    else:
        print("UNKNOWN:", title, s.reason_unknown())
    return False

ok = True
valid = [InRe(n1, nameRe), InRe(n2, nameRe)]
# P1：不同合法名的名下命名空间不相交
ok &= check("P1 不同插件名的命名空间不相交", valid + [n1 != n2], Not(And(own(n1, ns), own(n2, ns))))
# P2：合法名 + "/" 不可能是另一个合法名的前缀（P1 的核心引理，单独给出便于审阅）
ok &= check("P2 n1+'/' 不是合法名 n2 的前缀", valid, Not(PrefixOf(Concat(n1, slash), n2)))
# P3：mayUse 先判 policy；因此对 policy 命名空间，按名字放行的分支不可达——
#     即"放行"的条件是 isPolicy ∧ (只读 ∨ policy_write) 或 ¬isPolicy ∧ own。
write, cap = Bools("write cap")
allowed = If(isPolicy, Or(Not(write), cap), own(n1, ns))
ok &= check("P3 无 policy_write 的插件（含名为 policy 者）不能写 policy 命名空间",
            [InRe(n1, nameRe)], Implies(And(isPolicy, write, Not(cap)), Not(allowed)))
# P4：非 policy 命名空间上，放行 <=> 名下
ok &= check("P4 非 policy 命名空间：放行当且仅当名下", [InRe(n1, nameRe)], Implies(Not(isPolicy), allowed == own(n1, ns)))
import sys
sys.exit(0 if ok else 1)

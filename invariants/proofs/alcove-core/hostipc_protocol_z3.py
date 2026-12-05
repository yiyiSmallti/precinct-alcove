# INV-HI-3 的证明：hostipc.hello 的协议判定（internal/hostipc/hostipc.go:254-260）
#   name, major, _ := strings.Cut(hello.Protocol, "/")
#   supported = name == s.Protocol && major == m（对某个 m ∈ s.Majors）
# 在 Protocol 不含 "/"、m 非空的前提下，等价于 hello.Protocol == Protocol + "/" + m。
# 真实配置：runtime/bridge.go:197 Protocol="alcove-bridge"、app/pluginhost.go:129
# Protocol="alcove-plugin"，Majors 均为 {"1"}，满足前提。
# 模型对应：strings.Cut(s, sep) 在 s 中有 sep 时返回首个 sep 之前与之后的部分，
# 否则返回 (s, "", false)；下面 cut() 逐字对应。Z3 字符串理论按 Unicode 码点建模，
# Go 按字节比较；"/" 是单字节 ASCII，UTF-8 下首个 "/" 的字节位置与码点位置一一对应，
# 相等判定在两种表示下一致。
# 运行：python3 -I hostipc_protocol_z3.py   （期望：5 个 PROVEN，1 个 COUNTEREXAMPLE 说明 m 非空的前提必要；退出码 0）
from z3 import *

# strings.Cut 的关系式编码（比 IndexOf/SubString 好解）：
#   x 不含 "/"           ⇒ name = x, major = ""
#   x = a ++ "/" ++ b 且 a 不含 "/"（即首个 "/"） ⇒ name = a, major = b
x, P, m, name, major, a, b = Strings("x P m name major a b")
sl = StringVal("/")
CUT = Or(And(Not(Contains(x, sl)), name == x, major == StringVal("")),
         And(x == Concat(a, sl, b), Not(Contains(a, sl)), name == a, major == b))
accept = And(name == P, major == m)
exact = x == Concat(P, StringVal("/"), m)
noslash = Not(Contains(P, StringVal("/")))
nonempty = m != StringVal("")

def check(title, premises, goal, expect_unsat=True):
    s = Solver()
    s.set("timeout", 60000)
    s.add(CUT, *premises)
    s.add(Not(goal))
    r = s.check()
    if r == unsat:
        print("PROVEN:", title)
        return expect_unsat
    if r == sat:
        mo = s.model()
        print("COUNTEREXAMPLE:", title, {str(v): mo.eval(v, model_completion=True) for v in (x, P, m)})
        return not expect_unsat
    print("UNKNOWN:", title, s.reason_unknown())
    return False

ok = True
ok &= check("accept => x == P/m (P 无 '/'，m 非空)", [noslash, nonempty], Implies(accept, exact))
ok &= check("x == P/m => accept (P 无 '/')", [noslash], Implies(exact, accept))
# 白名单对多个 Majors：接受当且仅当等于列表中某一项（逐项析取，上面两条对每一项成立即可）。
m1, m2 = Strings("m1 m2")
acc2 = Or(And(name == P, major == m1), And(name == P, major == m2))
ex2 = Or(x == Concat(P, StringVal("/"), m1), x == Concat(P, StringVal("/"), m2))
ok &= check("两个 Majors 时 accept <=> x ∈ {P/m1, P/m2}", [noslash, m1 != StringVal(""), m2 != StringVal("")], acc2 == ex2)
# 前提必要性：m 为空串时，不带斜杠的 "P" 也会被接受（与 "P/" 并存）——真实配置无空 Major。
ok &= check("前提 m 非空是必要的", [noslash], Implies(accept, exact), expect_unsat=False)
# 真实配置的具体实例（P 为两个真实协议名，Majors = {"1"}）
for real in ("alcove-bridge", "alcove-plugin"):
    ok &= check("真实配置 %s：accept <=> x == %s/1" % (real, real),
                [P == StringVal(real), m == StringVal("1")], accept == exact)
import sys
sys.exit(0 if ok else 1)

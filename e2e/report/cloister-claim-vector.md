# 成员声明：Alcove 验 Cloister 签的声明（Charter ADR 0012 B7）

darwin/arm64 · 2026-12-09T02:32:44Z

复现：`go test -tags e2e ./e2e -run '^TestCloisterClaimVector$' -count=1 -v`。声明来自 precinct-cloister `npm run e2e:member-claim` 写的 e2e/report/member-claim-vector.json，复制在 e2e/testdata/ 下（或用 ALCOVE_E2E_CLAIM_VECTOR 指别处的）。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| Cloister 的 e2e（member-claim.ts）签的真声明，用它策略快照里的公钥验过，内容和 Cloister 写的一致 | PASS | org_e2e / zhangsan / mesh-laptop-0001 |
| 同一份声明过期两分钟以后、签发前两分钟以前都不认，换一把公钥也不认 | PASS | member claim expired or not yet valid · member claim not signed by the organisation |

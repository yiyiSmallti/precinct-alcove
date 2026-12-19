# dsh：未安装 · bot 对话的「/」菜单、技能条目和出错命令

darwin/arm64 · 2026-12-19T12:09:29Z

复现：`go test -tags e2e ./e2e -run '^TestBotSkillInTheWindow$' -count=1 -v`（需要 DOVETAIL_DAILY_TGZ 或 DOVETAIL_DIR、ALCOVE_E2E_NODE、ALCOVE_E2E_INDEX_BIN、ALCOVE_RUNTIME_MODULES）。真实 daily 插件在真实 Index 上跑两个 bot 的大脑，脚本模型作答，窗口按主人的操作来点；阿桂派编码活、装了带 poteto-mode 的签名 pstack 测试包，写手不派。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 阿桂（派编码活）的对话框输入「/」，菜单里有 /poteto-mode | PASS |  |
| 从菜单选 /poteto-mode 填入、接着写「修登录页」发出：大脑这一轮带上了 poteto-mode 的正文 | PASS |  |
| 这一轮结束后，记录里是一行收起的「用了 2 个技能…」，技能正文和出错命令的输出都没摊开 | PASS | 用了 2 个技能，运行了 ls /nonexistent-skill-7f3a |
| 点开这一组：「用技能：poteto-mode」「用技能：login-rules」各一行，出错的命令一行标着「失败」，都收着 | PASS |  |
| 点开 poteto-mode 那一行：写明技能所在目录，不摊正文 | PASS |  |
| 点开大脑自己读的 login-rules 那一行：写明它在阿桂文件夹里的位置，不摊正文 | PASS |  |
| 写手（不派编码活）的「/」菜单里没有 /poteto-mode | PASS |  |
| 设备全程未起过 dsh 进程 | PASS | 按 Node 启动入口记录 |
| 设备启动过 Index | PASS | 按 Node 启动入口记录 |

# 名词、重复和危险操作

- 界面上不再有内部名字：poteto-mode、pstack、worktree、调参、签名索引、星核、Gitea、基线版本/写回、Ticket、最近会话、预发布版本串，都换成用户读得懂的说法或收进悬停说明。`internal/shell/design_values_test.go` 加了 `ui-word` 规则：界面字符串里再出现这些词就报错，白名单 0 条（import 路径与 struct tag 不算界面字符串；确要保留就写 `// ui-word: 理由`）。
- 同一样东西不说两遍：步骤行报过的文件名，文件卡头不再报（task-open 里 `data/2026-07.csv` 只剩一行，详情仍能「打开」）；项目页的面包屑不再重复大标题；卡片标题与它唯一的字段同名时（「项目名称」）只画标题，标签留给读屏；样例页里「评审中」与「需要评审」留一个，「Ticket T-311」改「单号 T-311」，「基线版本 6，…已写回版本 7」改「3 个文件有变化。」
- 危险操作收进一处：模型设置的每张服务卡把红「删除」收进「⋯ › 删除服务…」，再问一次「确认删除」；「参数」从裸文字变成小号次要按钮，悬停说清它开的是上下文与思考强度；当前模型那格用与「使用」同高同边的选中态，换模型时列宽不跳。「拒绝」统一成危险色（复核面板的样例页也带 `style: danger`）；「卸载」的入口也是危险的安静面，仍要点「确认卸载」才真的卸。
- 看板一套词：筛选胶囊与行上的标签都说 审批 / 提问 / 通知 / 失败（请求、定夺、终端、加联系人统一成「通知」，并多一个「通知」筛选）；执行者与分支从列表行挪到预览标题行，发起人不再截成「In…」；行上没有列名的「712K」去掉，上下文数字留在预览里并带名字；时间列对齐，来源没给时间的行画「—」，plugin 送来的等待项记下第一次出现的时间再显示。
- 文案改成产品口吻：「运行命令要你点头才能继续」→「等你批准运行命令 · 已运行 4 步」；任务跑着时输入框的占位改成「任务进行中，回车把消息排到下一轮」；「住处」不再指设备，侧栏设定行、自动化的提示和 app 给用户看的错误与通知都说「设备 / 这台设备」。
- 模型设置：点开一个服务后表单摆在段首，不再排在十五个胶囊下面被窗口底边切掉（「API key」那一行看得见）；胶囊仍在下方，换服务照旧一次点完，胶囊统一最小宽度，换行排成列。

截图（`.uiux/eta/`，浅色/深色各一张）：

- `task-open-light.png` `task-open-dark.png`：文件名只说一次，步骤组的说法，输入框占位。
- `project-board-light.png` `project-board-dark.png`：项目名不再出现三次。
- `project-issue-light.png` `project-issue-dark.png`：状态只留一个，「拒绝」是危险色，差异卡片不再说基线版本。
- `settings-model-light.png` `settings-model-dark.png`：服务卡上不再有红「删除」，「参数」是按钮，「使用中」是选中态，表单在段首。
- `settings-light.png` `settings-dark.png`：模型行的 使用 / 使用中 同尺寸。
- `waiting-groups-light.png` `waiting-groups-dark.png`、`waiting-ask-light.png` `waiting-ask-dark.png`：行的词与筛选一致，发起人不再截断，时间补上。
- `tasks-index-light.png` `tasks-index-dark.png`：没有列名的数字去掉，时间列对齐。
- `plugin-detail-light.png` `plugin-detail-dark.png`、`daily-detail-light.png` `daily-detail-dark.png`：卸载是有危险色的入口。

样例页数据（`internal/shell/testdata/project/issue.json`）里那几处重复的词也一起改了；真实页面由 precinct-cloister 提供，同样的措辞要在它自己的仓库里改。

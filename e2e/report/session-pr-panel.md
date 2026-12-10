# 终端会话侧栏「拉取请求」：Gitea

darwin/arm64 · 2026-12-09T15:49:58Z

复现：`go test -p 2 -tags e2e ./internal/shell -run '^TestSessionPRPanelGiteaEndToEnd$' -count=1 -v`。临时仓库的 origin 是替身 Gitea（子路径 /git，仓库 acme/app），origin 带账号 member，仓库里配了 useHttpPath、只对完整路径 git/acme/app.git 和账号 member 答 tok-e2e 的 git 凭据助手；替身 Gitea 没带这份凭据的请求一律 401。走侧栏自己的 refreshPR、forge.Lookup 和绘制。

| 步骤 | 结果 | 说明 |
| --- | --- | --- |
| 分支还没有 PR：侧栏没有「拉取请求」卡片，会话没有关联 | PASS | ![](session-pr-panel/01-no-pr.png) |
| PR 开出后：按分支找到第 2 页上打开的 #7（跳过别的分支的 #3，也不取同分支已关闭的旧 #5），显示标题、分支、「检查中」、检查和评论，标题栏出现「PR #7」，会话关联到它 | PASS | ![](session-pr-panel/02-open-ci-running.png) |
| CI 通过、评审第 2 页要求修改（第 1 页是同一人先前的批准）：读完所有页，状态是「要求修改」不是「可以合并」，评审意见和行内评论（greet.go:3）都在 | PASS | ![](session-pr-panel/03-changes-requested.png) |
| 合并后分支删掉、文件夹回到 main：会话仍显示关联的 #7「已合并」 | PASS | ![](session-pr-panel/04-merged.png) |
| 重启 Alcove 后：session-prs.json 里存着会话和 PR 的关联，侧栏照样显示 #7「已合并」 | PASS | ![](session-pr-panel/05-after-restart.png) |
| 每个 API 请求都带着成员自己的 git 凭据（Basic member/tok-e2e），没有弹提示 | PASS |  |

替身 Gitea 收到的请求：

```
/git/api/v1/version
/git/api/v1/repos/acme/app/pulls
/git/api/v1/repos/acme/app/pulls
/git/api/v1/repos/acme/app/pulls
/git/api/v1/repos/acme/app/pulls
/git/api/v1/repos/acme/app/pulls
/git/api/v1/repos/acme/app/commits/abc123/status
/git/api/v1/repos/acme/app/issues/7/comments
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7
/git/api/v1/repos/acme/app/commits/abc123/status
/git/api/v1/repos/acme/app/issues/7/comments
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews/3/comments
/git/api/v1/repos/acme/app/pulls/7
/git/api/v1/repos/acme/app/commits/abc123/status
/git/api/v1/repos/acme/app/issues/7/comments
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews/3/comments
/git/api/v1/repos/acme/app/pulls/7
/git/api/v1/repos/acme/app/commits/abc123/status
/git/api/v1/repos/acme/app/issues/7/comments
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews
/git/api/v1/repos/acme/app/pulls/7/reviews/3/comments
```

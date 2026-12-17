# 新任务的独立副本

在本机个人 Git 仓库的新任务页，打开「运行设置」或「选择目录」，选择「独立副本」。聊天和本机终端都可使用。项目默认值按本机仓库根目录保存。关闭自动创建后，仍可以选择「仅本次创建独立副本」。

- 基线可填本地分支、远程跟踪分支或本机已有的提交。留空时使用项目默认基线，再留空则使用当前 HEAD。
- 自动生成的分支默认使用 `alcove/` 前缀。可以改成其他前缀、留空，或使用有效的 Git 用户名。手填分支名时忽略前缀，重名时追加数字。
- 稀疏检出接受逗号分隔的仓库相对目录。Git 使用锥形模式，保留顶层文件和通往所选目录的各级文件。工作区本身是子目录时，也会检出该目录。
- 「仓库的其他副本」列出 Git 登记的其他检出目录。选择「从此提交开始」会新建副本，原目录的未提交改动不会带入。

粘贴与 origin 对应的 GitHub 或 Gitea PR、Issue 链接，点击「从 PR 或 Issue 导入」再点「读取链接」。私有仓库可以填写访问令牌，读取成功后保存到凭据库。获取缺少的 PR 提交使用现有 Git 远端权限。应用后先检查标题、正文和基线再发送。普通 Issue 没有独立提交，沿用所选基线。

## 仓库配置

在仓库根目录放置 `alcove.yaml`。没有该文件时读取 `orca.yaml`。下面的示例适用于 macOS。

```yaml
env:
  APP_MODE: development
scripts:
  setup: |
    echo "$APP_MODE" > .local-mode
  archive: |
    echo "$ALCOVE_BRANCH" >> "$ALCOVE_ROOT_PATH/.local-archives"
worktree:
  sharedDirectories:
    - .cache
  include:
    - .env.local
    - config/local/*.json
```

请将本地文件和缓存加入仓库的忽略规则。共享目录必须已存在并被 Git 忽略。macOS 创建符号链接，Windows 创建目录联接，修改会直接影响原目录。`include` 按 Git 路径规则复制未跟踪文件，跳过符号链接和已有目标。也可以在根目录的 `.worktreeinclude` 中逐行填写已忽略文件或目录的相对路径，支持以 # 开头的注释。

脚本在副本根目录以当前用户身份执行，macOS 使用 Bash，Windows 使用 cmd 批处理语法。首次使用及配置变化后需要确认信任。选择其他基线时会检查其提交里的配置。选中「跳过项目配置」可跳过本次的脚本和项目共享、复制规则，Alcove 原有的依赖与环境文件处理仍然生效。

初始化完成后才会启动任务。若脚本失败，保留副本供检查。最后一个使用副本的任务被移除时，在删除目录前执行归档脚本。脚本失败会保留副本。在「工作区空间」清理副本、移除工作区时也会先请你确认归档脚本。自动清理会跳过有归档脚本的副本。

脚本可用 `ALCOVE_ROOT_PATH`、`ALCOVE_WORKTREE_PATH`、`ALCOVE_WORKSPACE_NAME`、`ALCOVE_BRANCH` 和 `ALCOVE_BASE` 读取原目录、副本目录、副本名、分支名和起始提交。兼容 `ORCA_ROOT_PATH`、`ORCA_WORKTREE_PATH`、`ORCA_WORKSPACE_NAME`。请勿在 YAML 中写入密钥。

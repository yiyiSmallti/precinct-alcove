# SSH、WSL 和常驻宿主

## 从桌面连接

1. 在系统 SSH 客户端配置好登录方式。Alcove 调用系统的 `ssh`，跳板、代理、MFA 和 FIDO2 硬件密钥都按 `~/.ssh/config` 生效，不改写 SSH 配置。
2. 打开「设置 → 设备 → 读取主机列表」。SSH 列出 `~/.ssh/config` 和 Include 文件中的具体 Host 别名。Windows 还会读取 WSL 发行版，排除 Docker 的内部发行版。读取列表不会启动发行版。
3. 选择目标，点「连接并新建任务」。第一次连接的主机会显示指纹，核对后点「信任并连接」，由 ssh 写进 known_hosts。`StrictHostKeyChecking yes` 的主机仍只接受已知密钥。已知主机的密钥变了一律拒绝，即使配置里关掉了检查。密码、验证码、PIN 也在此页填写，不保存。
4. 远端没有安装时，Alcove 从本仓库的发布页（或「更新源」设置的镜像）下载同版本的 `alcove-host-<版本>-linux-amd64.tar.gz` 或 `linux-arm64.tar.gz`，用 SHA256SUMS 核对，并验证随包的 `.sig` 签名（和桌面更新同一把密钥，镜像换了包或拿旧版冒充都会被拒绝），再经 SSH 部署到远端的 `~/.alcove-host`，远端不需要联网。也可以填写本机宿主包的路径，这时不验签，请只用可信来源的包。远端 PATH 里已有支持 `--host attach` 的 alcove，或 macOS 远端装有 Alcove.app 时直接使用。远端已经运行独立服务时连接那个服务。远端需要 POSIX shell，Linux 需要 glibc，不支持 Alpine 这类 musl 系统和 Windows 远端。
5. 连接后在远端选择目录、配置需要的模型服务并发送任务。已连接的目标也可从新任务的「选择目录 → 运行主机」和侧栏底部的设备列表进入。切换主机会切换整个窗口，文件和模型密钥留在各自主机上。
6. 网络中断会自动重试，任务不停。连续十次连不上就停下等待，系统报告网络恢复、电脑唤醒或解锁后重新开始，也可以点「立即重连」。身份变化或认证失败时停止重试。下次打开 Alcove 会在后台恢复没有手动断开的主机，其间不弹出验证，需要密码的主机请手动连接。没在运行的 WSL 发行版不会被唤醒。
7. 「断开」结束连接和转发，远端宿主和任务继续运行。任务能否跨登出继续取决于主机的进程清理策略。关闭 WSL 发行版、重启系统或终止宿主都会中断任务。
8. 由 Alcove 部署的宿主和本机版本不同时，会出现「更新远端」。有任务在运行时不会更新。旧版本保留在 `~/.alcove-host/previous`。

端口转发逐条添加、移除，改动立即保存在本机，已连接时点「重新连接」生效。某个端口被占用只影响那条转发，原因显示在连接状态里，腾出端口后点「立即重连」。网络硬断后，远端的旧 SSH 会话可能还占着「远端 → 本机」的端口，重连时 Alcove 会结束自己留下的那个会话再绑定一次，不动其他 SSH 会话。

监听地址指定为 127.0.0.1。远端实际绑定还受 sshd 的 GatewayPorts 控制。SSH 和 WSL 都通过标准输入输出传输控制指令。自动启动的宿主使用单独的 `~/.alcove-host/data`，默认不开启 TCP 监听。查看其状态可在远端执行以下命令。已有安装时请换成相应的可执行路径。

```sh
ALCOVE_DATA_DIR="$HOME/.alcove-host/data" ~/.alcove-host/current/alcove --host status
```

## 独立服务

Linux 可直接解压宿主包，保留 alcove 和 runtime 的相邻位置。包里带有和桌面版相同的七个第一方插件，首次启动时装好。Pi、Codex、dsh 的托管下载目前没有 Linux 版，要用它们需先在这台主机装好对应的命令行工具。在固定安装目录执行命令。独立服务使用现有设备配对通道，默认监听 29443 端口。请在可信网络使用，按需设置防火墙。

```sh
./alcove --host service install --dry-run
./alcove --host service install
./alcove --host service status
./alcove --host status
./alcove --host pair
./alcove --host revoke <设备ID> --yes
./alcove --host stop --yes
./alcove --host update          # 查看最新版本
./alcove --host update --yes    # 下载、校验、替换
./alcove --host service uninstall --yes
```

- macOS 使用用户 LaunchAgent，Linux 使用 systemd 用户服务。Linux 上要跨登出运行，需为该账户执行 `loginctl enable-linger`，安装时会提示。不会覆盖已有的不同服务配置。安装时用 `ALCOVE_DATA_DIR` 指定数据目录，之后的管理命令会自动找到它。数据目录正被窗口使用，或密钥存在系统钥匙串里（在这台 Mac 上开过窗口就是这样），安装会直接拒绝，并给出换独立目录的命令。安装后会等宿主真正应答，一分钟内没起来就报错并指出日志位置。
- Windows 使用管理员终端执行 `.\alcove-host.cmd service install`，它和 Alcove.exe 在同一个文件夹。上面的 `./alcove --host …` 在 Windows 上都写成 `.\alcove-host.cmd …`。直接运行 `Alcove.exe --host …` 也能看到输出，但终端不会等它结束。服务使用 LocalService 账户，读不到用户目录里的程序，需先把整个 Alcove 文件夹放到公共位置。它也用不了你账户里登录过的 Claude Code、Codex 等命令行工具。管理命令也使用管理员终端。服务数据位于 ProgramData 下的 AlcoveHost，卸载服务时保留。
- 不安装服务时，`alcove --host` 在前台运行。服务模式不打印配对码。执行 pair 可获取十分钟内有效的一次性配对码，生成新码会使旧码失效。
- `stop` 在有任务运行时拒绝，`--force` 会中断它们。已安装的服务会自动重新启动。
- `update` 在 Linux 上更新程序和运行时，旧文件备份为同目录的 `*.bak-*`。下载的包同样要验签，也不会退回更旧的版本。服务空闲时立即重启到新版本，有任务时等下次启动。`update <新可执行文件> <该文件的SHA256> --yes` 只替换程序，适用于离线主机和其他平台；整包的校验值不适用于解压后的程序。macOS 和 Windows 的完整更新在 Alcove 窗口里进行。

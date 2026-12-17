# SSH、WSL 和常驻宿主

## 从桌面连接

1. 在系统 SSH 客户端配置好登录方式和跳板。先在终端核对目标和跳板的公钥指纹。Alcove 使用系统的 `ssh`，只连接已受信任的目标，不改写 SSH 配置或接受变更的密钥。
2. 打开「设置 → 设备 → 读取主机列表」。SSH 列出 `~/.ssh/config` 和 Include 文件中的具体 Host 别名。Windows 还会读取 WSL 发行版，排除 Docker 的内部发行版。读取列表不会启动发行版。
3. 选择目标。远端 Linux 或 WSL 尚未安装时，从对应版本的发布页取得匹配的 `alcove-host-<版本>-linux-amd64.tar.gz` 或 `linux-arm64.tar.gz`，用发布页的 SHA256SUMS 核对后，填写本机文件的绝对路径。也可以预先安装支持 `--host attach` 的 alcove 到远端 PATH。macOS 远端可使用已安装的 Alcove.app。远端需要 POSIX shell。
4. 点「连接并新建任务」。如需二次验证，按系统提示或在此页验证。连接成功后在远端选择目录、配置需要的模型服务并发送任务。已连接的目标也可从新任务的「选择目录 → 运行主机」和侧栏底部的设备列表进入。切换主机会切换整个窗口，文件和模型密钥留在各自主机上。
5. 在「设置 → 设备」点「断开」可结束连接和转发。服务器仍会运行。网络中断会自动重试，身份变化或认证失败时需手动检查。任务能否跨登出继续取决于主机的进程清理策略。关闭 WSL 发行版、重启系统或终止宿主都会中断任务。

SSH 转发规则用逗号分隔。保存后每次连接该别名时恢复，清空再保存可取消。更改时先断开连接。

- `L:8080:localhost:80` 让本机 8080 通向远端所见的 localhost:80。
- `R:9090:localhost:9000` 让远端 9090 通向本机所见的 localhost:9000。

监听地址指定为 127.0.0.1。远端实际绑定还受 sshd 的 GatewayPorts 控制。SSH 和 WSL 都通过标准输入输出传输控制指令。自动启动的宿主使用单独的 `~/.alcove-host/data`，默认不开启 TCP 监听。查看其状态可在远端执行以下命令。已有安装时请换成相应的可执行路径。

```sh
ALCOVE_DATA_DIR="$HOME/.alcove-host/data" ~/.alcove-host/current/alcove --host status
```

## 独立服务

Linux 可直接解压宿主包，保留 alcove 和 runtime 的相邻位置。在固定安装目录执行命令。独立服务使用现有设备配对通道，默认监听 29443 端口。请在可信网络使用，按需设置防火墙。

```sh
./alcove --host service install --dry-run
./alcove --host service install
./alcove --host status
./alcove --host pair
./alcove --host revoke <设备ID> --yes
./alcove --host update <新版本的可执行文件路径> <该文件的SHA256> --yes
```

- macOS 使用用户 LaunchAgent，Linux 使用 systemd 用户服务。需要跨登出运行时，检查系统管理员是否为该账户启用 lingering。不会覆盖已有的不同服务配置。通过 `ALCOVE_DATA_DIR` 指定独立数据目录时，管理命令也要使用同一设置。请勿和已有窗口的数据目录混用。
- Windows 使用管理员终端执行 `alcove.exe --host service install`，服务使用 LocalService 账户，程序及运行时需安装在该账户可读取的固定目录。管理命令也使用管理员终端。服务数据位于 ProgramData 下的 AlcoveHost。
- 不安装服务时，`alcove --host` 在前台运行。服务模式不打印配对码。执行 pair 可获取十分钟内有效的一次性配对码，生成新码会使旧码失效。
- update 校验并替换单个可执行文件，保留旧文件备份，重启后生效。请使用同平台、相同架构的可信裸程序和对应摘要。整包的校验值不适用于解压后的程序。需要同时更新运行时或签名应用时，请使用完整安装包。

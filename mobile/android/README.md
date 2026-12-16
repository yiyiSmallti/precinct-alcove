# AlcoveGO for Android

Android 8.0 及以上，支持 ARM 和 x86 的 32 位及 64 位设备。包名为 `cloud.precinct.alcovego`。

## 使用

在[官网下载页](https://alcove.precinct.cloud/download/#android)下载 APK。已安装 0.1.0 正式版的用户可直接覆盖安装，保留配对记录。首次使用正式版时，如原来装了本地预览签名版，请先卸载预览版。卸载会移除本机配对记录，电脑上的项目和会话保留。

1. 在电脑打开「设置 › 设备 › 快速配对 › 生成配对码」。
2. 在手机扫码或粘贴完整配对码，核对两端安全码后继续。也可以先打开本机演示。
3. 「消息」按助手或最近会话浏览，也可查找、发起会话或与 Bot 对话。「项目」可浏览电脑目录、添加文件夹、改名和移除项目。「待办」处理审批、提问、任务面板和运行中的任务。
4. 会话的「选项」可调整执行者、权限和运行设置。「查看改动并评论」可按文件选择行并批量发送评论。终端会话可打开终端画面、发送按键和恢复运行。支持 Markdown、图表、Mermaid、OpenUI 和隔离的 HTML 预览。会话内可直接看图表和流程图，点开可全屏查看。
5. 点左上角头像打开「我」，可切换电脑、接收电脑授予的账号、配置模型、停止运行时、打开远程桌面或开启后台任务提醒。电脑需保持在线。远程桌面要求直连及电脑端相关权限。Android 的后台提醒使用前台服务维持加密连接，断开、强制退出或系统结束进程后不能收到提醒。和 iOS 的 APNs 送达条件不同。

界面跟随系统切换深浅色。消息、项目、待办页面共用左上角的头像入口，点「我」中的「设置」可调整模型、上下文和自动压缩。

使用桌面端的 alcove-e2ee/1 和 alcove-remote/1。直连失败后按电脑提供的配置尝试 QUIC 打洞、Alcove 中继或自建中继。手机身份、受信电脑和授权用 Android Keystore 加密保存，配对码不落盘。忘记电脑只移除手机上的记录，撤销授权应在电脑的设备列表中移除手机。

## 构建、测试和发版

需要 JDK 17、仓库指定的 Go、Node 24、SDK Platform 35、Build Tools 35.0.0 和 NDK 28.2.13676358。设置 ANDROID_HOME，非默认 NDK 位置设置 ANDROID_NDK_HOME。macOS 或 Linux 上运行以下命令。

```sh
cd mobile/android
npm ci --ignore-scripts
./build.sh test
./build.sh
```

测试在回环接口上使用桌面端真实握手和配对码，检查过期码、身份与安全码、通知、跨帧消息和重连。构建从 Maven Central 获取带固定摘要的加密库与扫码库，复用 iOS 应用图标和共用的 OpenUI 资源。WebView 依赖来自 npm 锁文件，运行时只从包内加载。默认构建生成仅供测试的签名并输出 `build/AlcoveGO.apk`。

正式版需要递增清单中的 versionCode 和 versionName，设置 ALCOVE_KEYSTORE、ALCOVE_ALIAS、ALCOVE_STORE_PASS 和 ALCOVE_KEY_PASS 后构建。必须沿用首发密钥，证书 SHA-256 为 `67056a5aa0295b93340e3f65ea92622c052647cfaaf5694d6aaacebee950786f`。密钥和密码不得提交。使用 apksigner verify --print-certs 检查证书，安装到测试机复核，再发布独立的 alcovego-android-v 版本标签、APK 和校验文件。发布时使用 --latest=false 保持电脑版更新地址。更新网站的下载元数据后，核对线上文件的 SHA-256 和证书。

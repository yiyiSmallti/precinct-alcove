AlcoveGO is the remote control for Alcove, a desktop app for working with AI coding agents (download: https://alcove.precinct.cloud). Normally you pair the phone with your own computer by scanning a QR code that Alcove shows on the desktop. Pairing with a real computer would give its user control of that machine, so for review we built a demo computer that runs entirely inside the app. It needs no desktop, account or network connection.

How to open the demo computer:

1. Open AlcoveGO. The first screen is titled 连接你的电脑 ("Connect your computer").
2. Allow camera access when asked. There is no scan button to tap: the dark camera box in the middle of that screen starts scanning on its own.
3. Point the camera at the attached demo QR code (demo-qr.png). Pairing starts as soon as the code is recognized.
   Or, without the camera, paste this code into the text field under 或者粘贴配对码 ("or paste a pairing code"). Tap the field and type it, or copy it and tap the 粘贴 (Paste) button next to the field, then tap 配对 (Pair) at the bottom:
   alcove-demo:v1:apple-review
4. A confirmation screen shows the demo computer 演示电脑 ("Demo computer"). Tap 一致，开始使用 ("Match, start using") at the bottom.

What to try. A banner at the top of every tab reads 演示模式 · 本机模拟，没有连接真实电脑 ("Demo mode, simulated on this phone, not connected to a real computer"). Everything below is canned sample data:

- 消息 (Messages): open a conversation or start a new one and send any message. The agent's reply streams in live.
- 待办 (To do): one command waiting for approval (允许一次 = Allow once, 拒绝 = Reject) and one question to answer. After you answer, the conversation continues.
- 项目 (Projects): the sample projects 示例项目 and 个人网站. In 示例项目, open 终端 (Terminal) and type commands such as help, ls or git status. The terminal is simulated and runs nothing.
- In the conversation 整理 README 的安装步骤, tap the conversation's title at the top and choose 查看改动并评论 (View changes and comment) to see a diff and leave review comments.

To remove the demo computer, tap the person icon at the top left, open 设置 (Settings) → 已配对的电脑 (Paired computers), tap the … next to 演示电脑 and choose 忘记这台电脑 (Forget this computer).

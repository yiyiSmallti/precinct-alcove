package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

// When to try again after the remote desktop stopped, and what to say once trying is over.
final class ScreenRetry {
  enum Cause {
    OFFLINE, // the phone has no network
    COMPUTER, // the computer does not answer
    NO_PATH, // connected, but only over a relay that carries no picture
    PERMISSION, // the computer may not record its screen
    OUTDATED, // its Alcove is too old or misses the screen helper
    UNSUPPORTED, // not a Mac, or too old a one
    REFUSED, // this phone may only look at chats
    ENDED, // the computer said why
    NO_PICTURE, // the relay started, and nothing came
    DECODER
  }

  private static final long[] WAIT = {300, 1000, 2000, 4000, 8000, 15_000};
  // The iPhone's numbers. Tries that run into timeouts end on patience, not on their number.
  static final long STEADY = 10_000, PATIENCE = 60_000;

  private int tries;
  private long playingSince = -1, triesSince;

  // From what the computer answered: it sends words, not causes.
  static Cause from(int code, String message, boolean mayRecord) {
    if (code == -32040 || code == -32041) return Cause.REFUSED;
    if (code == -32601
        || message.contains("unknown remote method")
        || message.contains("alcove-screen-helper")) return Cause.OUTDATED;
    if (message.contains("macOS 13")) return Cause.UNSUPPORTED;
    if (!mayRecord || message.contains("TCC")) return Cause.PERMISSION;
    return Cause.ENDED;
  }

  // Trying again by itself only helps with what passes by itself. What the computer refused, or
  // gave to another viewer, is for the person to start again.
  static boolean passes(Cause c) {
    return c == Cause.OFFLINE
        || c == Cause.COMPUTER
        || c == Cause.NO_PICTURE
        // The direct way often comes back a little after the relayed one.
        || c == Cause.NO_PATH;
  }

  // Milliseconds until the next try, or -1 to stop and show the error.
  long next(Cause c, long now) {
    // A picture that comes and goes at once is not a recovery.
    if (playingSince >= 0 && now - playingSince >= STEADY) tries = 0;
    playingSince = -1;
    if (tries == 0) triesSince = now;
    if (!passes(c) || tries == WAIT.length || now - triesSince >= PATIENCE) return -1;
    return WAIT[tries++];
  }

  void playing(long now) {
    if (playingSince < 0) playingSince = now;
  }

  void reset() {
    tries = 0;
    playingSince = -1;
  }

  // In words: what happened, why, then what to do about it.
  static String[] words(Cause c) {
    String retry = tr("回到手机，点重试");
    switch (c) {
      case OFFLINE:
        return new String[] {tr("手机没有网络"), tr("网络恢复后会自动重新连接。"), tr("检查 Wi-Fi 或蜂窝数据")};
      case COMPUTER:
        return new String[] {
          tr("连不上电脑"), tr("电脑可能在睡眠、关机，或者没有联网。"), tr("唤醒电脑，确认它能上网"),
          tr("确认电脑上的 Alcove 开着"), retry
        };
      case NO_PATH:
        return new String[] {
          tr("手机和电脑连不成直连"), tr("聊天可以走中继，远程桌面的画面需要两边直接互连。"),
          tr("让手机和电脑连同一个 Wi-Fi"), tr("手机开着 VPN 的话，先关掉"), tr("常在外面用，可以在电脑上配置高速中继")
        };
      case PERMISSION:
        return new String[] {
          tr("电脑没有允许录屏"), tr("macOS 需要你允许 Alcove 录制屏幕，手机才看得到画面。"),
          tr("在电脑上打开 Alcove 的「设置 › 设备」"), tr("在「远程桌面权限」里给「屏幕录制」添加权限"), retry
        };
      case OUTDATED:
        return new String[] {
          tr("电脑上的 Alcove 需要更新"), tr("这个版本还没有远程桌面要用的功能。"), tr("在电脑上把 Alcove 更新到最新版"), retry
        };
      case UNSUPPORTED:
        return new String[] {tr("这台电脑不支持远程桌面"), tr("远程桌面需要 macOS 13 或更新版本的 Mac。")};
      case REFUSED:
        return new String[] {tr("电脑不允许这部手机操作"), tr("可以在电脑上 Alcove 的「设置 › 设备」里修改。")};
      case DECODER:
        return new String[] {tr("手机解不开这路画面"), tr("画面对这部手机来说可能太大了。"), tr("把画质换成「省流量」再试")};
      default:
        return new String[] {
          tr("无法建立远程桌面连接"), tr("电脑上的屏幕共享没有启动起来。"), tr("点重试"), tr("还是不行，就在电脑上重新打开 Alcove")
        };
    }
  }

  // The other causes say it all; to these the computer's own words add something.
  static boolean explains(Cause c) {
    return c != Cause.ENDED && c != Cause.UNSUPPORTED && c != Cause.REFUSED;
  }
}

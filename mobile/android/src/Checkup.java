package cloud.precinct.alcovego;

import static cloud.precinct.alcovego.Strings.tr;

import java.util.*;

// Turns what a check of the network and the computers found into what to try.
final class Checkup {
  static final String NETWORK = "network",
      COMPUTER = "computer",
      SAME_NETWORK = "sameNetwork",
      VPN = "vpn",
      FIREWALL = "firewall",
      REPAIR = "repair",
      ALERTS = "alerts";
  static final List<String> ALL =
      Arrays.asList(COMPUTER, SAME_NETWORK, FIREWALL, VPN, REPAIR, ALERTS);

  // Most likely first. Nothing when every computer answered.
  static List<String> causes(
      boolean network, boolean wifi, boolean vpn, int online, int away, int refused) {
    if (!network) return Collections.singletonList(NETWORK);
    List<String> out = new ArrayList<>();
    if (refused > 0) out.add(REPAIR);
    if (away == 0) return out;
    out.add(COMPUTER);
    // One computer answering clears this phone's own network.
    if (online == 0) {
      if (vpn) out.add(VPN);
      if (!wifi) out.add(SAME_NETWORK);
    }
    if (wifi) out.add(SAME_NETWORK);
    out.add(FIREWALL);
    return out;
  }

  static String title(String cause) {
    switch (cause) {
      case NETWORK:
        return tr("手机没有联网");
      case COMPUTER:
        return tr("电脑没开或 Alcove 没在运行");
      case SAME_NETWORK:
        return tr("手机和电脑不在同一个网络");
      case VPN:
        return tr("手机开着 VPN");
      case FIREWALL:
        return tr("电脑的防火墙拦住了连接");
      case REPAIR:
        return tr("电脑不再认识这部手机");
      default:
        return tr("收不到通知");
    }
  }

  static List<String> steps(String cause) {
    switch (cause) {
      case NETWORK:
        return Arrays.asList(tr("打开 Wi-Fi 或移动数据后再试。"));
      case COMPUTER:
        return Arrays.asList(
            tr("确认电脑已开机、没有睡眠。"), tr("在电脑上打开 Alcove，保持运行。"), tr("电脑刚换过网络时，重启一次 Alcove。"));
      case SAME_NETWORK:
        return Arrays.asList(
            tr("让手机和电脑连上同一个 Wi-Fi 或路由器。访客网络通常互不相通。"), tr("不在一起时，在电脑的「设置 › 设备」里开启跨网连接，然后重新配对。"));
      case VPN:
        return Arrays.asList(tr("先关掉 VPN 再试，或在 VPN 里允许访问局域网。"));
      case FIREWALL:
        return Arrays.asList(
            tr("macOS：在「系统设置 › 网络 › 防火墙」里允许 Alcove。"),
            tr("Windows：在「允许应用通过防火墙」里勾选 Alcove 的专用网络。"),
            tr("公司或学校的网络可能禁止设备互连，可以换手机热点试试。"));
      case REPAIR:
        return Arrays.asList(tr("在电脑的「设置 › 设备」里查看这部手机还在不在。"), tr("不在的话，重新生成配对码并配对。"));
      default:
        return Arrays.asList(
            tr("在「设置 › 通知」里打开后台提醒，再发一条测试通知。"),
            tr("在系统设置里允许 AlcoveGO 发通知，并关闭勿扰模式。"),
            tr("在系统的电池设置里允许 AlcoveGO 在后台运行。"),
            tr("强制退出应用后收不到提醒，需要重新打开。"));
    }
  }
}

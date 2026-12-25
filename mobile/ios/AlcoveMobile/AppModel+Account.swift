import AlcoveKit
import Foundation

/// The account a paired computer handed over, and its other computers.
extension AppModel {
    // MARK: the account

    /// Picks up the account if the desktop in front was told to hand it to
    /// this phone, and drops it if the desktop that handed it took it back.
    func syncAccount(_ s: RemoteSession, desk: TrustedDesktop, generation gen: Int) async {
        guard let identity, let g = try? await s.accountGrant(), gen == generation else { return }
        if let a = PhoneAccount(g, from: desk, local: identity) {
            if a != account {
                try? TrustStore.saveAccount(a)
                account = a
            }
            accountHint = nil
        } else {
            if !g.granted, account?.grantedBy == desk.id {
                TrustStore.deleteAccount()
                account = nil
                myComputers = []
            }
            accountHint = g.reason
        }
    }

    /// Lists the account's desktops online now.
    func findMyComputers() async {
        guard let account, !myComputersBusy else { return }
        guard let signal = account.signalURL, !signal.isEmpty else {
            myComputersError = String(localized: "交出账号的电脑「\(account.grantedByName)」没打开「通过 Alcove 服务从外网连接」")
            return
        }
        guard !account.groupSecrets.isEmpty else {
            myComputersError = String(localized: "这个账号暂时不能在外网找到其他电脑：在「\(account.grantedByName)」上收回再重新把账号交给这部手机试试")
            return
        }
        myComputersBusy = true
        defer { myComputersBusy = false }
        do {
            myComputers = try await AccountGroup.list(signalURL: signal, secrets: account.groupSecrets)
            myComputersError = nil
        } catch {
            myComputersError = error.localizedDescription
        }
        myComputersLoaded = true
    }

    func isPaired(_ m: AccountGroup.Member) -> Bool {
        desktops.contains { $0.id == m.deviceID && $0.publicKey == m.publicKey }
    }

    /// Connects to one of the account's desktops: one already paired is
    /// just selected; another is joined on the account and then kept.
    @discardableResult
    func join(_ m: AccountGroup.Member) async -> Bool {
        if isPaired(m) {
            select(m.deviceID)
            return true
        }
        guard let identity, let account, joining == nil else { return false }
        joining = m.deviceID
        defer { joining = nil }
        do {
            let (desk, s) = try await Connector.join(m, account: account, local: identity)
            try acceptPairing(desk, s)
            return true
        } catch {
            notice = String(localized: "连接「\(m.name)」失败：\(error.localizedDescription)")
            return false
        }
    }

    /// Forgets the account on this phone. Desktops that accepted the phone
    /// keep trusting it until it is removed there.
    func forgetAccount() {
        TrustStore.deleteAccount()
        account = nil
        myComputers = []
        myComputersLoaded = false
    }
}

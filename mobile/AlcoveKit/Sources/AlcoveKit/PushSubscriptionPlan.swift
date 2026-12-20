/// Selects background push targets independently of the desktop open in the UI.
public enum PushSubscriptionPlan {
    public static func targets(
        _ paired: [TrustedDesktop], enabled: Bool, pendingRevocations: Set<String>
    ) -> [TrustedDesktop] {
        paired.filter { !$0.isDemo && (enabled || pendingRevocations.contains($0.id)) }
    }
}

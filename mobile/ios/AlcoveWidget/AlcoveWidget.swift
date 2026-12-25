import AlcoveShared
import SwiftUI
import WidgetKit

/// How many things wait on you, on the home and lock screens. The app and
/// the notification extension write the count and ask for a new timeline.
@main
struct AlcoveWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: AlertStore.widget, provider: WaitingProvider()) { WaitingView(entry: $0) }
            .configurationDisplayName("等你处理")
            .description("显示电脑上等你确认和回答的件数。")
            .supportedFamilies([.systemSmall, .accessoryCircular, .accessoryRectangular, .accessoryInline])
    }
}

struct WaitingEntry: TimelineEntry {
    var date: Date
    /// nil before the app has seen a computer.
    var count: AlertCount?
}

struct WaitingProvider: TimelineProvider {
    private var now: WaitingEntry { WaitingEntry(date: Date(), count: AlertStore.shared?.waiting) }

    func placeholder(in context: Context) -> WaitingEntry { WaitingEntry(date: Date(), count: AlertCount(requests: 2, other: 0, at: Date())) }
    func getSnapshot(in context: Context, completion: @escaping (WaitingEntry) -> Void) { completion(context.isPreview ? placeholder(in: context) : now) }
    func getTimeline(in context: Context, completion: @escaping (Timeline<WaitingEntry>) -> Void) {
        completion(Timeline(entries: [now], policy: .never))
    }
}

struct WaitingView: View {
    @Environment(\.widgetFamily) private var family
    var entry: WaitingEntry

    private var total: Int { entry.count?.total ?? 0 }
    private var number: String { entry.count == nil ? "–" : "\(total)" }
    private var line: LocalizedStringKey {
        entry.count == nil ? "打开 AlcoveGO 后显示" : total == 0 ? "没有等你处理的事" : "等你处理"
    }

    var body: some View {
        content
            .containerBackground(.background, for: .widget)
            .widgetURL(URL(string: "alcove-go://waiting"))
            .accessibilityElement(children: .combine)
    }

    @ViewBuilder private var content: some View {
        switch family {
        case .accessoryCircular:
            ZStack {
                AccessoryWidgetBackground()
                VStack(spacing: 0) {
                    Image(systemName: "tray.full").font(.caption2)
                    Text(number).font(.title2.weight(.semibold).monospacedDigit())
                }
            }
        case .accessoryRectangular:
            HStack(spacing: 8) {
                Text(number).font(.title.weight(.semibold).monospacedDigit())
                VStack(alignment: .leading) {
                    Text("AlcoveGO").font(.caption.weight(.semibold))
                    Text(line).font(.caption)
                }
                Spacer(minLength: 0)
            }
        case .accessoryInline:
            Label { total > 0 ? Text("\(total) 件等你处理") : Text(line) } icon: { Image(systemName: "tray.full") }
        default:
            VStack(alignment: .leading, spacing: 4) {
                Label("AlcoveGO", systemImage: "tray.full").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                Spacer(minLength: 0)
                Text(number).font(.system(size: 46, weight: .semibold, design: .rounded).monospacedDigit())
                    .foregroundStyle(total > 0 ? Color.orange : Color.primary)
                Text(line).font(.footnote)
                if let at = entry.count?.at {
                    // The count is from then; the computer may have moved on.
                    Text("更新于 \(at.formatted(.dateTime.month().day().hour().minute()))")
                        .font(.caption2).foregroundStyle(.secondary).lineLimit(1).minimumScaleFactor(0.7)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        }
    }
}

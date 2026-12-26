import AlcoveKit
import SwiftUI

// A group chat on the phone: the rooms 消息 lists beside the bots, and the
// page of one. The desktop keeps the room and answers remote.room.*; the
// phone shows what it reads and sends the owner's words, stop, pause and
// 看过了，继续 through the same connection the bots' chats use.

/// A message the phone could not send yet, kept with the id it was given
/// so a retry is the same message on the desktop (sent once).
struct RoomOutboxItem: Identifiable, Equatable {
    var id: String
    var text: String
    var at: Date
}

/// What the page and the list ask of the model, kept apart from the views
/// so the rules are plain.
enum RoomChatModel {
    /// Whether the desktop turned a message down for good (a refusal to
    /// show, not a connection to wait for): an RPC answer, not a lost link.
    static func isRefused(_ error: Error) -> Bool {
        if case AlcoveError.rpc(let code, _) = error { return code != -32601 && code != -32041 && code != -32040 }
        return false
    }

    /// The header's one line of counts: 进行中 / 完成 of the group's cards.
    static func counts(_ room: RoomSummary) -> String? {
        let active = room.activeCards ?? 0, done = room.doneCards ?? 0, queued = room.queuedCards ?? 0
        guard (room.totalCards ?? 0) > 0 || active > 0 || done > 0 else { return nil }
        var parts = [String(localized: "\(active) 张进行中"), String(localized: "\(done) 张完成")]
        if queued > 0 { parts.append(String(localized: "\(queued) 张排队")) }
        return parts.joined(separator: " · ")
    }

    /// The list's chip for a room: what it waits on first, then that it
    /// works, then that it is paused by the owner.
    static func chip(_ room: RoomSummary) -> (text: String, tone: Tone)? {
        if room.isWaiting { return (String(localized: "等你看过了"), .waiting) }
        if room.isReplying { return (String(localized: "回复中"), .running) }
        if room.isPaused { return (String(localized: "已暂停"), .stopped) }
        return nil
    }

}

/// The top of a group's page, pinned: the goal in at most two lines, the
/// card counts, and what the group waits for with the button that clears it.
struct RoomHeader: View {
    var room: RoomSummary
    var readOnly: Bool
    var confirm: () -> Void
    var resume: () -> Void

    var body: some View {
        VStack(spacing: 6) {
            if let goal = room.goal, !goal.isEmpty {
                Text(goal)
                    .font(.footnote)
                    .foregroundStyle(Pc.ink3)
                    .lineLimit(2)
                    .frame(maxWidth: .infinity, alignment: .center)
                    .multilineTextAlignment(.center)
                    .accessibilityIdentifier("room-goal")
            }
            if let line = RoomChatModel.counts(room) {
                Text(line)
                    .font(.caption.monospacedDigit())
                    .foregroundStyle(Pc.ink3)
                    .frame(maxWidth: .infinity, alignment: .center)
                    .accessibilityIdentifier("room-counts")
            }
            if let w = RoomRules.waiting(room) {
                Banner(tone: w.confirm ? .waiting : .stopped, text: w.title, detail: room.pauseReason) {
                    if !readOnly {
                        if w.confirm {
                            Button("看过了，继续", action: confirm)
                                .buttonStyle(.borderedProminent).controlSize(.small)
                                .accessibilityIdentifier("room-confirm")
                        }
                        if w.resume {
                            Button("继续", action: resume)
                                .buttonStyle(.bordered).controlSize(.small)
                                .accessibilityIdentifier("room-resume")
                        }
                    }
                }
                .accessibilityIdentifier(w.confirm ? "room-waiting" : "room-paused")
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .background(Pc.paper.opacity(0.96))
    }
}

// MARK: - List

/// One row for a group chat in 消息, beside the bots' rows: its members'
/// faces together, the name, who said what last, and what it waits on.
struct RoomThreadRow: View {
    @Environment(Navigator.self) private var nav
    var room: RoomSummary

    var body: some View {
        Button { nav.push(.room(room.id)) } label: {
            HStack(spacing: 12) {
                RoomAvatar(room: room, size: 50)
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(room.name).font(.body.weight(.semibold)).foregroundStyle(Pc.ink).lineLimit(1)
                        Spacer(minLength: 4)
                        if let at = room.last?.at {
                            Text(room.isReplying ? String(localized: "进行中") : When.ago(at))
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(room.isReplying ? Pc.accent : Pc.ink3)
                        }
                    }
                    HStack(spacing: 6) {
                        Text(room.preview(String(localized: "还没有消息")))
                            .font(.subheadline).foregroundStyle(Pc.ink3).lineLimit(1)
                        Spacer(minLength: 4)
                        if let chip = RoomChatModel.chip(room) {
                            StatusChip(text: chip.text, tone: chip.tone)
                        }
                    }
                }
            }
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(RowPress())
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("room-row-\(room.id)")
    }
}

/// A group's picture: up to three of its members' faces on one round
/// ground, as the desktop's sidebar draws it.
struct RoomAvatar: View {
    var room: RoomSummary
    var size: CGFloat = 50

    var body: some View {
        let members = Array(room.roster.prefix(3))
        Group {
            if members.isEmpty {
                Image(systemName: "person.3.fill")
                    .font(.system(size: size * 0.4, weight: .semibold))
                    .foregroundStyle(Pc.ink2)
                    .frame(width: size, height: size)
                    .background(Pc.well, in: Circle())
            } else if members.count == 1 {
                RoomMemberFace(member: members[0], size: size)
            } else {
                ZStack {
                    Circle().fill(Pc.well)
                    ForEach(Array(members.enumerated()), id: \.element.id) { i, m in
                        let side = size * (members.count == 2 ? 0.54 : 0.5)
                        RoomMemberFace(member: m, size: side)
                            .offset(x: offset(i, count: members.count, side: side).x, y: offset(i, count: members.count, side: side).y)
                    }
                }
                .frame(width: size, height: size)
                .clipShape(Circle())
            }
        }
        .accessibilityHidden(true)
    }

    private func offset(_ i: Int, count: Int, side: CGFloat) -> CGPoint {
        if count == 2 {
            return CGPoint(x: -side * 0.46 + CGFloat(i) * side * 0.92, y: 0)
        }
        let d = side * 0.5
        switch i {
        case 0: return CGPoint(x: -d * 0.9, y: -d * 0.6)
        case 1: return CGPoint(x: d * 0.9, y: -d * 0.6)
        default: return CGPoint(x: 0, y: d * 0.8)
        }
    }
}

/// One member's face: the assistant's portrait, a local coding CLI's
/// logo, a stone the desktop named, or a stable portrait of its own.
struct RoomMemberFace: View {
    var member: RoomMember
    var size: CGFloat = 50

    var body: some View {
        if member.avatar == "index" || member.id == "index" {
            AgentAvatar(agent: AgentContact(kind: Permission.indexKind, title: member.name, runtime: nil), size: size)
        } else {
            BotAvatar(bot: BotSummary(id: member.id, name: member.name, signature: nil, avatar: member.avatar,
                                      source: (member.avatar ?? "").hasPrefix("agent:") ? "local-agent" : "self",
                                      home: "", homeName: nil, status: "online"), size: size)
        }
    }
}

// MARK: - Page

/// The page of one group chat: its goal and counts on top, the messages
/// (the owner's on the right), what the group waits on with 继续 and
/// 看过了，继续, and a composer whose @ picks a member.
struct RoomChatPage: View {
    @Environment(AppModel.self) private var model
    var roomID: String
    @State private var opened = false
    @State private var draft = ""
    @State private var sending = false
    @State private var mention: (start: Int, word: String)?
    @State private var mentionPick = 0
    @FocusState private var focused: Bool
    private var style = ChatStyle()

    init(roomID: String) { self.roomID = roomID }

    private var room: RoomSummary? { model.openRoom?.id == roomID ? model.openRoom : model.room(id: roomID) }
    private var posts: [RoomPost] { model.roomPosts[roomID] ?? [] }
    private var outbox: [RoomOutboxItem] { model.roomOutbox[roomID] ?? [] }
    private var disabled: Bool { model.readOnly || !model.online }

    private func send(_ text: String? = nil) {
        let original = (text ?? draft).trimmingCharacters(in: .whitespacesAndNewlines)
        guard !original.isEmpty else { return }
        submit {
            let outcome = await model.sendToRoom(roomID, text: original)
            // The words leave the composer when they went in, or when they
            // moved to a bubble that retries them; only a refusal keeps
            // them here, to be fixed and sent again.
            let same = draft.trimmingCharacters(in: .whitespacesAndNewlines) == original
            if same, outcome != .refused { draft = "" }
            mention = nil
        }
    }

    private func submit(_ action: @escaping @MainActor () async -> Void) {
        guard !sending, !model.readOnly, model.online else { return }
        sending = true
        Task {
            defer { sending = false }
            await action()
        }
    }

    var body: some View {
        let r = room
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 12) {
                    if posts.isEmpty && outbox.isEmpty && model.roomHistoryLoading.contains(roomID) {
                        ProgressView().frame(maxWidth: .infinity).padding(.top, 36)
                    } else if posts.isEmpty && outbox.isEmpty {
                        Text("还没有消息，发一条开始吧")
                            .font(.footnote).foregroundStyle(Pc.ink3)
                            .frame(maxWidth: .infinity).padding(.top, 36)
                    }
                    ForEach(posts) { p in
                        RoomPostBubble(post: p, members: r?.roster ?? [])
                            .id(p.id)
                    }
                    ForEach(outbox) { item in
                        RoomOutboxBubble(item: item,
                                         retry: { submit { await model.retryRoom(item, in: roomID) } },
                                         drop: { model.dropRoom(item, in: roomID) })
                            .id("outbox-" + item.id)
                    }
                    Color.clear.frame(height: 1).id("room-bottom")
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(Pc.paper.ignoresSafeArea())
            .refreshable {
                await model.refresh()
                await model.loadRoomHistory(roomID)
            }
            .onChange(of: posts.last?.id) {
                withAnimation(.snappy) { proxy.scrollTo("room-bottom", anchor: .bottom) }
            }
            .onChange(of: outbox.last?.id) {
                withAnimation(.snappy) { proxy.scrollTo("room-bottom", anchor: .bottom) }
            }
            .onAppear {
                guard !opened else { return }
                opened = true
                DispatchQueue.main.async { proxy.scrollTo("room-bottom", anchor: .bottom) }
            }
        }
        .modifier(ConversationDesktop())
        .navigationTitle(r?.name ?? String(localized: "群聊"))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar(.hidden, for: .tabBar)
        // Pinned above the messages, so 继续 and 看过了，继续 are in view
        // the moment the page opens on its newest message.
        .safeAreaInset(edge: .top, spacing: 0) {
            if let r { RoomHeader(room: r, readOnly: model.readOnly, confirm: { submit { await model.confirmRoomPoint(roomID) } }, resume: { submit { await model.setRoomPaused(roomID, paused: false) } }) }
        }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            VStack(spacing: 0) {
                // Above the composer: who is answering, and a way to stop it.
                if let r, r.isReplying {
                    HStack(spacing: 8) {
                        StatusMark(tone: .running, size: 12)
                        Text("成员正在回复").font(.footnote).foregroundStyle(Pc.ink3)
                        Spacer()
                        if !model.readOnly {
                            Button("停止") { submit { await model.stopRoom(roomID) } }
                                .buttonStyle(.bordered).controlSize(.small)
                                .accessibilityIdentifier("room-stop")
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.vertical, 6)
                    .accessibilityElement(children: .contain)
                    .accessibilityIdentifier("room-replying")
                }
                if let m = mention, !choices(m).isEmpty, focused {
                    RoomMentionPicker(choices: choices(m), picked: mentionPick) { member in
                        let out = RoomMention.insert(draft, start: m.start, caret: caret, member: member)
                        draft = out.text
                        self.mention = nil
                    }
                }
                if !model.readOnly {
                    HStack(alignment: .bottom, spacing: 8) {
                        TextField(String(localized: "给群成员发消息…"), text: $draft, axis: .vertical)
                            .font(style.body)
                            .lineLimit(1...5)
                            .focused($focused)
                            .sendsOnReturn($draft, focused: focused, send: { send() })
                            .disabled(disabled)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 10)
                            .onChange(of: draft) { _, _ in updateMention() }
                            .accessibilityIdentifier("room-input")
                        let empty = draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                        Button(action: { send() }) {
                            SendLabel(ready: !empty && !disabled, sending: sending)
                        }
                        .buttonStyle(.plain)
                        .disabled(empty || disabled || sending)
                        .accessibilityLabel("发送")
                    }
                    .padding(6)
                    .modifier(ComposerSurface(focused: focused && !disabled, sending: sending))
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .background(Pc.paper.opacity(0.96))
                }
            }
        }
        .task(id: roomID) {
            model.roomPageID = roomID
            await model.loadRooms()
            await model.loadRoomHistory(roomID)
        }
        .onDisappear { if model.roomPageID == roomID { model.roomPageID = nil } }
    }

    // MARK: @ picker

    /// The caret as the picker sees it: the end of the text, the only
    /// position a multi-line field reports.
    private var caret: Int { draft.count }

    private func updateMention() {
        if let q = RoomMention.query(in: draft, caret: caret) {
            if q.start != mention?.start || q.word != mention?.word { mentionPick = 0 }
            mention = q
        } else {
            mention = nil
        }
    }

    private func choices(_ m: (start: Int, word: String)) -> [RoomMember] {
        guard let room else { return [] }
        return RoomRules.mentionChoices(m.word, in: room)
    }
}

/// The members an @ may name, as a row of chips above the composer.
private struct RoomMentionPicker: View {
    var choices: [RoomMember]
    var picked: Int
    var choose: (RoomMember) -> Void

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(Array(choices.enumerated()), id: \.element.id) { i, m in
                    Button { choose(m) } label: {
                        HStack(spacing: 6) {
                            RoomMemberFace(member: m, size: 20)
                            Text(m.mention).font(.subheadline.weight(.medium))
                        }
                        .foregroundStyle(i == picked ? Pc.onAccent : Pc.ink)
                        .padding(.horizontal, 10).padding(.vertical, 6)
                        .background(i == picked ? Pc.accent : Pc.well, in: Capsule())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(String(localized: "提及 \(m.name)"))
                }
            }
            .padding(.horizontal, 16)
        }
        .frame(minHeight: 36)
        .accessibilityIdentifier("room-mentions")
    }
}

/// One message: the owner's on the right in the accent, a member's on the
/// left under their face and name, in Markdown as the desktop shows it.
struct RoomPostBubble: View {
    var post: RoomPost
    var members: [RoomMember]

    var body: some View {
        if post.isMine {
            VStack(alignment: .trailing, spacing: 4) {
                Text(post.text)
                    .font(ChatStyle().body)
                    .foregroundStyle(Pc.onAccent)
                    .textSelection(.enabled)
                    .padding(.horizontal, 14).padding(.vertical, 10)
                    .background(Pc.accent, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                if let at = post.at { Text(When.ago(at)).font(.caption2).foregroundStyle(Pc.ink3) }
            }
            .frame(maxWidth: .infinity, alignment: .trailing)
            .padding(.leading, 44)
            .accessibilityElement(children: .combine)
            .accessibilityLabel(String(localized: "我：\(post.text)"))
        } else {
            let member = members.first { $0.name == post.sender }
            HStack(alignment: .top, spacing: 8) {
                RoomMemberFace(member: member ?? RoomMember(id: post.sender, name: post.sender, avatar: nil), size: 28)
                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Text(post.sender).font(.caption.weight(.semibold)).foregroundStyle(Pc.ink2)
                        if let at = post.at { Text(When.ago(at)).font(.caption2).foregroundStyle(Pc.ink3) }
                    }
                    if post.failed == true {
                        Label(post.text, systemImage: "exclamationmark.triangle")
                            .font(.footnote).foregroundStyle(Pc.danger).textSelection(.enabled)
                    } else {
                        AssistantText(text: post.text, streaming: false)
                            .padding(.horizontal, 14).padding(.vertical, 10)
                            .background(Pc.raised, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                    }
                }
            }
            .padding(.trailing, 44)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityElement(children: .combine)
            .accessibilityLabel(String(localized: "\(post.sender)：\(post.text)"))
        }
    }
}

/// A message that did not go: kept on the page with 重试 and a way to
/// drop it.
private struct RoomOutboxBubble: View {
    var item: RoomOutboxItem
    var retry: () -> Void
    var drop: () -> Void

    var body: some View {
        VStack(alignment: .trailing, spacing: 6) {
            Text(item.text)
                .font(ChatStyle().body)
                .foregroundStyle(Pc.ink)
                .textSelection(.enabled)
                .padding(.horizontal, 14).padding(.vertical, 10)
                .background(Pc.btn, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(Pc.danger.opacity(0.5), lineWidth: 1))
            HStack(spacing: 10) {
                Text("没发出去").font(.caption2).foregroundStyle(Pc.danger)
                Button("重试", action: retry).font(.caption2.weight(.semibold)).accessibilityIdentifier("room-retry")
                Button("放弃", action: drop).font(.caption2).foregroundStyle(Pc.ink3)
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 44)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("room-outbox-\(item.id)")
    }
}

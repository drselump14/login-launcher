// LoginLauncherProgress: a small floating window showing login-launcher's
// progress. Reads the JSON state file written by `login-launcher run`
// (~/Library/Caches/login-launcher/state.json) and closes itself a few
// seconds after all apps are handled.
//
// Usage: LoginLauncherProgress [--state PATH] [--close-after SECONDS]

import AppKit
import SwiftUI

// MARK: - State file (mirrors state.go)

struct AppState: Decodable, Identifiable {
    var id: String { name }
    let name: String
    let delay: Int
    let settle: Bool
    let status: String
    let detail: String?
    let at: Date?
}

struct LauncherState: Decodable {
    let pid: Int
    let start: Date
    let done: Bool
    let end: Date?
    let idle: Int
    let calm: Bool
    let target: Int
    let apps: [AppState]

    var finished: Int { apps.filter { ["opened", "running", "failed"].contains($0.status) }.count }
    var failed: Int { apps.filter { $0.status == "failed" }.count }
}

/// Go writes RFC 3339 with up to 9 fractional digits; Foundation parses at most 3.
func parseGoTime(_ s: String) -> Date? {
    var str = s
    if let dot = str.firstIndex(of: "."),
       let tz = str[dot...].firstIndex(where: { $0 == "Z" || $0 == "+" || $0 == "-" }) {
        let frac = str[str.index(after: dot)..<tz]
        str = String(str[..<dot]) + "." + String(frac.prefix(3)).padding(toLength: 3, withPad: "0", startingAt: 0) + String(str[tz...])
    }
    let f = ISO8601DateFormatter()
    f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    if let d = f.date(from: str) { return d }
    f.formatOptions = [.withInternetDateTime]
    return f.date(from: str)
}

func loadState(_ url: URL) -> LauncherState? {
    guard let data = try? Data(contentsOf: url) else { return nil }
    let dec = JSONDecoder()
    dec.dateDecodingStrategy = .custom { d in
        let s = try d.singleValueContainer().decode(String.self)
        guard let date = parseGoTime(s) else {
            throw DecodingError.dataCorrupted(.init(codingPath: d.codingPath, debugDescription: "bad date \(s)"))
        }
        return date
    }
    return try? dec.decode(LauncherState.self, from: data)
}

func fmtDur(_ t: TimeInterval) -> String {
    let s = max(0, Int(t))
    return s < 60 ? "\(s)s" : String(format: "%dm%02ds", s / 60, s % 60)
}

// MARK: - Model

final class Model: ObservableObject {
    @Published var state: LauncherState?
    @Published var now = Date()
    @Published var doneSeen: Date?
    let url: URL
    let closeAfter: Int
    var onDoneTimeout: () -> Void = {}

    init(url: URL, closeAfter: Int) {
        self.url = url
        self.closeAfter = closeAfter
    }

    func tick() {
        now = Date()
        if let s = loadState(url) { state = s }
        guard let s = state, s.done else { return }
        if doneSeen == nil { doneSeen = now }
        if closeAfter > 0, let d = doneSeen, now.timeIntervalSince(d) >= Double(closeAfter) {
            onDoneTimeout()
        }
    }
}

// MARK: - Views

struct Row: View {
    let app: AppState
    let state: LauncherState
    let now: Date

    var body: some View {
        HStack(spacing: 8) {
            icon.frame(width: 16)
            Text(app.name)
                .foregroundStyle(app.status == "pending" ? .secondary : .primary)
                .lineLimit(1)
            Spacer(minLength: 12)
            Text(status)
                .font(.system(.callout, design: .monospaced))
                .foregroundStyle(color)
                .lineLimit(1)
        }
        .font(.system(size: 13))
    }

    var color: Color {
        switch app.status {
        case "opened": return .green
        case "running": return .secondary
        case "failed": return .red
        case "settle": return .orange
        case "network": return .teal
        case "waiting": return .yellow
        default: return .secondary
        }
    }

    @ViewBuilder var icon: some View {
        switch app.status {
        case "opened": Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
        case "running": Image(systemName: "checkmark.circle").foregroundStyle(.secondary)
        case "failed": Image(systemName: "xmark.circle.fill").foregroundStyle(.red)
        case "settle", "network": ProgressView().controlSize(.mini)
        case "waiting": Image(systemName: "clock").foregroundStyle(.yellow)
        default: Image(systemName: "circle.dotted").foregroundStyle(.tertiary)
        }
    }

    var status: String {
        switch app.status {
        case "opened": return "opened " + fmtDur((app.at ?? now).timeIntervalSince(state.start))
        case "running": return "already running"
        case "failed": return "failed"
        case "settle": return "waiting for calm"
        case "network": return "waiting for network"
        case "waiting":
            let left = state.start.addingTimeInterval(Double(app.delay)).timeIntervalSince(now)
            return left > 0 ? "in " + fmtDur(left.rounded(.up)) : "next"
        default: return "at +" + fmtDur(Double(app.delay))
        }
    }
}

struct ContentView: View {
    @ObservedObject var model: Model
    var close: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            header
            if let s = model.state {
                ProgressView(value: Double(s.finished), total: Double(max(1, s.apps.count)))
                    .tint(s.done ? .green : .accentColor)
                calmLine(s)
                Divider()
                VStack(alignment: .leading, spacing: 5) {
                    ForEach(s.apps) { Row(app: $0, state: s, now: model.now) }
                }
                Divider()
                footer(s)
            } else {
                Text("Waiting for login-launcher…").foregroundStyle(.secondary)
            }
        }
        .padding(16)
        .frame(width: 380)
        .fixedSize(horizontal: false, vertical: true)
    }

    var header: some View {
        HStack {
            Image(systemName: "bolt.horizontal.circle.fill").foregroundStyle(.blue)
            Text("login-launcher").font(.headline)
            if let s = model.state {
                Text("+" + fmtDur((s.done ? (s.end ?? model.now) : model.now).timeIntervalSince(s.start)))
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(.secondary)
                Spacer()
                Text("\(s.finished)/\(s.apps.count)")
                    .font(.system(.callout, design: .monospaced))
                    .foregroundStyle(.secondary)
            } else {
                Spacer()
            }
            Button(action: close) { Image(systemName: "xmark") }
                .buttonStyle(.borderless)
                .keyboardShortcut(.cancelAction)
                .help("Close (apps keep loading)")
        }
    }

    @ViewBuilder func calmLine(_ s: LauncherState) -> some View {
        if s.calm {
            Label("System calm", systemImage: "leaf.fill").foregroundStyle(.green).font(.callout)
        } else if s.idle > 0 {
            Label("Waiting for calm: CPU idle \(s.idle)% (need \(s.target)%)", systemImage: "gauge.with.dots.needle.33percent")
                .foregroundStyle(.orange).font(.callout)
        } else {
            Label("Calm check starts soon", systemImage: "gauge.with.dots.needle.0percent")
                .foregroundStyle(.secondary).font(.callout)
        }
    }

    @ViewBuilder func footer(_ s: LauncherState) -> some View {
        if s.done {
            let total = fmtDur((s.end ?? model.now).timeIntervalSince(s.start))
            VStack(alignment: .leading, spacing: 2) {
                Label("\(s.finished - s.failed) apps ready in \(total)" + (s.failed > 0 ? " · \(s.failed) failed" : ""),
                      systemImage: "checkmark.seal.fill")
                    .foregroundStyle(s.failed > 0 ? .orange : .green)
                if model.closeAfter > 0, let d = model.doneSeen {
                    let left = max(0, Double(model.closeAfter) - model.now.timeIntervalSince(d))
                    Text("Closing in \(Int(left.rounded(.up)))s").font(.caption).foregroundStyle(.secondary)
                }
            }
        } else {
            Text("You can close this window; apps keep loading.")
                .font(.caption).foregroundStyle(.secondary)
        }
    }
}

// MARK: - App

final class Panel: NSPanel {
    override var canBecomeKey: Bool { true }
}

final class AppDelegate: NSObject, NSApplicationDelegate {
    var panel: Panel!
    var model: Model!
    var timer: Timer?

    func applicationDidFinishLaunching(_ note: Notification) {
        let args = CommandLine.arguments
        func value(_ flag: String) -> String? {
            guard let i = args.firstIndex(of: flag), i + 1 < args.count else { return nil }
            return args[i + 1]
        }
        let path = value("--state") ?? (NSHomeDirectory() + "/Library/Caches/login-launcher/state.json")
        let closeAfter = Int(value("--close-after") ?? "10") ?? 10
        model = Model(url: URL(fileURLWithPath: path), closeAfter: closeAfter)
        model.onDoneTimeout = { NSApp.terminate(nil) }

        let host = NSHostingView(rootView: ContentView(model: model, close: { NSApp.terminate(nil) }))
        panel = Panel(contentRect: .zero,
                      styleMask: [.nonactivatingPanel, .titled, .fullSizeContentView],
                      backing: .buffered, defer: false)
        panel.titleVisibility = .hidden
        panel.titlebarAppearsTransparent = true
        panel.isMovableByWindowBackground = true
        panel.level = .floating
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .stationary]
        panel.hidesOnDeactivate = false
        panel.isReleasedWhenClosed = false
        panel.title = "login-launcher"
        [.closeButton, .miniaturizeButton, .zoomButton].forEach { panel.standardWindowButton($0)?.isHidden = true }

        let blur = NSVisualEffectView()
        blur.material = .hudWindow
        blur.blendingMode = .behindWindow
        blur.state = .active
        host.translatesAutoresizingMaskIntoConstraints = false
        blur.addSubview(host)
        NSLayoutConstraint.activate([
            host.leadingAnchor.constraint(equalTo: blur.leadingAnchor),
            host.trailingAnchor.constraint(equalTo: blur.trailingAnchor),
            host.topAnchor.constraint(equalTo: blur.topAnchor),
            host.bottomAnchor.constraint(equalTo: blur.bottomAnchor),
        ])
        panel.contentView = blur

        model.tick()
        fit(host: host, center: true)
        panel.orderFrontRegardless()

        timer = Timer.scheduledTimer(withTimeInterval: 0.5, repeats: true) { [weak self] _ in
            guard let self else { return }
            self.model.tick()
            self.fit(host: host, center: false)
        }
    }

    /// Size the panel to its content; keep it centered on the main screen.
    func fit(host: NSView, center: Bool) {
        host.layoutSubtreeIfNeeded()
        let size = host.fittingSize
        guard size.width > 0, size.height > 0 else { return }
        let screen = NSScreen.main?.visibleFrame ?? .zero
        var frame = panel.frame
        if center || frame.size != size {
            frame.size = size
            frame.origin = NSPoint(x: screen.midX - size.width / 2, y: screen.midY - size.height / 2)
            panel.setFrame(frame, display: true)
        }
    }
}

@main
struct Main {
    static func main() {
        let app = NSApplication.shared
        let delegate = AppDelegate()
        app.delegate = delegate
        app.setActivationPolicy(.accessory) // no Dock icon, no menu bar
        app.run()
    }
}

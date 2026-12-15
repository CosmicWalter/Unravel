import AppKit
import SwiftUI
import Vision
import UniformTypeIdentifiers

// A local alternative when WeChat cannot forward a conversation bundle.
// Nothing is read from the clipboard until the user clicks Paste.
enum Recognition {
    static func text(_ data: Data) throws -> String {
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = .accurate
        request.recognitionLanguages = ["zh-Hans", "en-US"]
        request.usesLanguageCorrection = true
        try VNImageRequestHandler(data: data, options: [:]).perform([request])
        return (request.results ?? []).compactMap { $0.topCandidates(1).first?.string }
            .joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

struct ChatText: View {
    @State private var draft = ""
    @State private var status = "仅在本机识别，工具不会发送消息。"
    @State private var busy = false
    @State private var choosing = false

    private func append(_ text: String) {
        if !draft.isEmpty { draft += "\n\n" }
        draft += text
    }

    private func recognize(_ sources: [Data]) {
        guard !sources.isEmpty else { status = "没有找到可用的截图。"; return }
        busy = true
        status = "正在识别…"
        Task { @MainActor in
            var missed = 0
            for (index, data) in sources.enumerated() {
                status = "正在识别第 \(index + 1) / \(sources.count) 张"
                let value = await Task.detached(priority: .userInitiated) {
                    (try? Recognition.text(data)) ?? ""
                }.value
                if value.isEmpty { missed += 1 } else { append(value) }
            }
            busy = false
            status = missed == 0 ? "已合并，请核对时间、姓名和错误码。" : "有 \(missed) 张未识别，请改用清晰截图。"
        }
    }

    private func paste() {
        let board = NSPasteboard.general
        if let data = board.data(forType: .png) ?? board.data(forType: .tiff) {
            recognize([data])
        } else if let text = board.string(forType: .string), !text.isEmpty {
            append(text)
            status = "文字已追加，可继续粘贴。"
        } else {
            status = "剪贴板中没有文字或截图。"
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            Label("群聊转文字", systemImage: "text.viewfinder")
                .font(.title2.bold())
            Text("在微信中打开群聊记录，按 ⇧⌃⌘4 截取需要的内容，再点“粘贴追加”。")
                .foregroundStyle(.secondary)
            HStack {
                Button("粘贴追加", systemImage: "doc.on.clipboard", action: paste)
                Button("选择截图", systemImage: "photo.on.rectangle") { choosing = true }
                Spacer()
                if busy { ProgressView().controlSize(.small) }
                Text("\(draft.count) 字").foregroundStyle(.secondary)
            }.disabled(busy)
            TextEditor(text: $draft)
                .font(.body)
                .padding(8)
                .scrollContentBackground(.hidden)
                .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 9))
                .overlay(RoundedRectangle(cornerRadius: 9).stroke(Color.secondary.opacity(0.25)))
                .disabled(busy)
            HStack {
                Text(status).font(.callout).foregroundStyle(.secondary)
                Spacer()
                Button("复制全文", systemImage: "doc.on.doc") {
                    let board = NSPasteboard.general
                    board.clearContents()
                    let copied = board.setString(draft, forType: .string)
                    status = copied ? "已复制，粘贴到 ClawBot 私聊或 Unravel 工作台即可。" : "复制失败，请手动选择文字复制。"
                }
                .buttonStyle(.borderedProminent)
                .disabled(busy || draft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(22)
        .frame(minWidth: 550, minHeight: 410)
        .fileImporter(isPresented: $choosing, allowedContentTypes: [.image], allowsMultipleSelection: true) { result in
            guard case .success(let urls) = result else { status = "没有选择截图。"; return }
            guard urls.count <= 10 else { status = "请每次选择最多 10 张截图。"; return }
            let data = urls.sorted { $0.lastPathComponent.localizedStandardCompare($1.lastPathComponent) == .orderedAscending }
                .compactMap { url -> Data? in
                    let access = url.startAccessingSecurityScopedResource()
                    defer { if access { url.stopAccessingSecurityScopedResource() } }
                    return try? Data(contentsOf: url, options: .mappedIfSafe)
                }
            guard data.count == urls.count else { status = "部分图片无法读取，请重新选择。"; return }
            recognize(data)
        }
    }
}

@main
struct ChatTextApp: App {
    init() {
        if CommandLine.arguments.count == 3, CommandLine.arguments[1] == "--recognize" {
            do {
                let data = try Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[2]))
                print(try Recognition.text(data))
                exit(0)
            } catch {
                fputs("Image recognition failed.\n", stderr)
                exit(1)
            }
        }
    }
    var body: some Scene {
        Window("Unravel · 群聊转文字", id: "chat") { ChatText() }
            .defaultSize(width: 640, height: 520)
            .windowResizability(.contentMinSize)
    }
}

import UIKit
import UniformTypeIdentifiers
import OSLog

private enum ShareError: Error { case invalid, tooLarge, unavailable }

private enum Original: Encodable {
    case text(value: String)
    case link(value: String)
    case file(name: String, mime: String)

    static func load(_ provider: NSItemProvider, into destination: URL, remaining: Int) async throws -> Original {
        let types = provider.registeredTypeIdentifiers.compactMap { UTType($0) }
        if !types.contains(.fileURL) {
            if types.contains(.url) {
                let url: URL = try await withCheckedThrowingContinuation { continuation in
                    provider.loadObject(ofClass: NSURL.self) { object, _ in
                        guard let url = object as? URL else {
                            return continuation.resume(throwing: ShareError.invalid)
                        }
                        continuation.resume(returning: url)
                    }
                }
                guard ["http", "https"].contains(url.scheme?.lowercased()), url.host?.isEmpty == false,
                      url.user == nil, url.password == nil, url.absoluteString.utf8.count <= 4096
                else { throw ShareError.invalid }
                return .link(value: url.absoluteString)
            }
            if types.contains(where: { $0 == .text || $0.conforms(to: .plainText) }) && provider.suggestedName == nil {
                let text: String = try await withCheckedThrowingContinuation { continuation in
                    provider.loadObject(ofClass: NSString.self) { object, _ in
                        guard let text = object as? String else {
                            return continuation.resume(throwing: ShareError.invalid)
                        }
                        continuation.resume(returning: text)
                    }
                }
                guard !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
                      !text.contains("\0"), text.utf8.count <= 32768 else { throw ShareError.invalid }
                return .text(value: text)
            }
        }
        let suggestedName = provider.suggestedName
        let type = types.first(where: { $0.conforms(to: .data) && !$0.conforms(to: .url) })
        return try await withCheckedThrowingContinuation { continuation in
            @Sendable func copy(_ source: URL?) {
                do {
                    guard let source, source.isFileURL,
                          try source.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile == true
                    else { throw ShareError.invalid }
                    let input = try FileHandle(forReadingFrom: source)
                    defer { try? input.close() }
                    let limit = min(remaining, 16 << 20)
                    guard try input.seekToEnd() <= limit else { throw ShareError.tooLarge }
                    try input.seek(toOffset: 0)
                    var bytes = Data()
                    while let chunk = try input.read(upToCount: min(65536, limit + 1 - bytes.count)), !chunk.isEmpty {
                        bytes.append(chunk)
                        guard bytes.count <= limit else { throw ShareError.tooLarge }
                    }
                    try bytes.write(to: destination, options: .completeFileProtection)
                    let name = suggestedName ?? source.lastPathComponent
                    let safe = name.utf8.count <= 512 && !name.trimmingCharacters(in: .whitespaces).isEmpty && name != "." && name != ".."
                        && name.rangeOfCharacter(from: .controlCharacters.union(CharacterSet(charactersIn: "/\\"))) == nil
                    let mime = type?.preferredMIMEType ?? UTType(filenameExtension: source.pathExtension)?.preferredMIMEType
                    continuation.resume(returning: .file(name: safe ? name : "attachment", mime: mime ?? "application/octet-stream"))
                } catch { continuation.resume(throwing: error) }
            }
            if let type {
                provider.loadFileRepresentation(forTypeIdentifier: type.identifier) { source, _ in copy(source) }
            } else if types.contains(.fileURL) {
                provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier) { item, _ in
                    guard let url = item as? URL, url.isFileURL else { return copy(nil) }
                    let scoped = url.startAccessingSecurityScopedResource()
                    defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                    copy(url)
                }
            } else {
                copy(nil)
            }
        }
    }
}

private func enqueue(_ providers: [NSItemProvider]) async throws {
    let manager = FileManager.default
    guard (1...24).contains(providers.count),
          let group = manager.containerURL(forSecurityApplicationGroupIdentifier: "group.io.delino.lino")
    else { throw ShareError.unavailable }
    let inbox = group.appendingPathComponent("Library/Caches/Inbox", isDirectory: true)
    try manager.createDirectory(at: inbox, withIntermediateDirectories: true)
    for entry in try manager.contentsOfDirectory(at: inbox, includingPropertiesForKeys: [.creationDateKey]) {
        if let created = try? entry.resourceValues(forKeys: [.creationDateKey]).creationDate,
           created.timeIntervalSinceNow <= -900 {
            try? manager.removeItem(at: entry)
        }
    }
    let id = UUID().uuidString.lowercased()
    let staging = inbox.appendingPathComponent(".\(id)")
    try manager.createDirectory(at: staging, withIntermediateDirectories: false,
                                attributes: [.protectionKey: FileProtectionType.complete])
    defer { try? manager.removeItem(at: staging) }
    var remaining = 32 << 20
    var items = [Original]()
    for (index, provider) in providers.enumerated() {
        try Task.checkCancellation()
        let destination = staging.appendingPathComponent(String(index))
        let item = try await Original.load(provider, into: destination, remaining: remaining)
        if case .file = item {
            remaining -= try destination.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0
        }
        items.append(item)
    }
    try JSONEncoder().encode(["items": items]).write(to: staging.appendingPathComponent("items.json"), options: .completeFileProtection)
    try Task.checkCancellation()
    try manager.moveItem(at: staging, to: inbox.appendingPathComponent(id))
}

final class ShareViewController: UIViewController {
    private var started = false
    private var task: Task<Void, Never>?

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        guard !started, let context = extensionContext else { return }
        started = true
        let providers = context.inputItems.compactMap { $0 as? NSExtensionItem }.flatMap { $0.attachments ?? [] }
        let spinner = UIActivityIndicatorView(style: .large)
        spinner.center = view.center
        spinner.autoresizingMask = [.flexibleWidth, .flexibleHeight, .flexibleTopMargin, .flexibleBottomMargin]
        view.backgroundColor = .systemBackground
        view.addSubview(spinner)
        spinner.startAnimating()
        task = Task {
            do {
                try await enqueue(providers)
                spinner.stopAnimating()
                let alert = UIAlertController(title: "Lino", message: String(localized: "review"), preferredStyle: .alert)
                alert.addAction(UIAlertAction(title: String(localized: "done"), style: .default) { _ in
                    context.completeRequest(returningItems: nil)
                })
                present(alert, animated: true)
            } catch {
                Logger().error("lino_share_import_failed")
                spinner.stopAnimating()
                let alert = UIAlertController(title: "Lino", message: String(localized: "failed"), preferredStyle: .alert)
                alert.addAction(UIAlertAction(title: String(localized: "done"), style: .cancel) { _ in
                    context.cancelRequest(withError: CocoaError(.fileReadUnknown))
                })
                present(alert, animated: true)
            }
        }
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        task?.cancel()
    }
}

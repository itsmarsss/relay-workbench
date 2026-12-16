import AppKit
import WebKit

// The launcher owns Relay's process. This window attaches only to the origin
// it was given and leaves the running service alone when the window closes.
@MainActor
final class RelayWindow: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
    private let origin: URL
    private let smoke: Bool
    private var window: NSWindow!
    private var web: WKWebView!
    private var downloads: [ObjectIdentifier: WKDownload] = [:]
    private var checkingRender = false
    private var handlingFailure = false

    init(origin: URL, smoke: Bool) {
        self.origin = origin
        self.smoke = smoke
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let frame = NSRect(x: 0, y: 0, width: 1320, height: 860)
        let configuration = WKWebViewConfiguration()
        if smoke { configuration.websiteDataStore = .nonPersistent() }
        web = WKWebView(frame: frame, configuration: configuration)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsBackForwardNavigationGestures = true
        web.allowsMagnification = true
        web.autoresizingMask = [.width, .height]

        window = NSWindow(contentRect: frame, styleMask: [.titled, .closable, .miniaturizable, .resizable],
                          backing: .buffered, defer: false)
        window.title = "Relay"
        window.minSize = NSSize(width: 540, height: 420)
        window.isReleasedWhenClosed = false
        window.contentView = web
        installMenus()
        if smoke {
            DispatchQueue.main.asyncAfter(deadline: .now() + 25) {
                self.fail("WebKit timed out waiting for the workspace to render.")
            }
        } else {
            window.center()
            window.setFrameAutosaveName("RelayWorkspaceWindow")
            window.makeKeyAndOrderFront(nil)
            window.makeFirstResponder(web)
            NSApp.activate(ignoringOtherApps: true)
        }
        web.load(URLRequest(url: origin))
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }

    func applicationWillTerminate(_ notification: Notification) {
        for download in downloads.values { download.cancel(nil) }
        web?.stopLoading()
    }

    private func installMenus() {
        let bar = NSMenu()
        NSApp.mainMenu = bar
        func menu(_ title: String) -> NSMenu {
            let child = NSMenu(title: title)
            let parent = bar.addItem(withTitle: title, action: nil, keyEquivalent: "")
            parent.submenu = child
            return child
        }
        func item(_ menu: NSMenu, _ title: String, _ action: Selector, _ key: String = "",
                  modifiers: NSEvent.ModifierFlags = [.command], value: String? = nil) {
            let entry = menu.addItem(withTitle: title, action: action, keyEquivalent: key)
            entry.keyEquivalentModifierMask = modifiers
            if let value {
                entry.target = self
                entry.representedObject = value
            }
        }
        let app = menu("Relay")
        item(app, "About Relay", #selector(NSApplication.orderFrontStandardAboutPanel(_:)))
        app.addItem(.separator())
        item(app, "Settings…", #selector(command(_:)), ",", value: "#settings")
        app.addItem(.separator())
        item(app, "Hide Relay", #selector(NSApplication.hide(_:)), "h")
        item(app, "Hide Others", #selector(NSApplication.hideOtherApplications(_:)), "h", modifiers: [.option, .command])
        item(app, "Show All", #selector(NSApplication.unhideAllApplications(_:)))
        app.addItem(.separator())
        item(app, "Quit Relay", #selector(NSApplication.terminate(_:)), "q")

        let file = menu("File")
        item(file, "New Task…", #selector(command(_:)), "n", value: "new-task")
        item(file, "Direct Agent", #selector(command(_:)), "d", modifiers: [.shift, .command], value: "direct")
        item(file, "Relay Notes", #selector(command(_:)), "n", modifiers: [.shift, .command], value: "notes")
        file.addItem(.separator())
        item(file, "Close Window", #selector(NSWindow.performClose(_:)), "w")

        // Let the responder chain handle text editing in WebKit and system panels.
        let edit = menu("Edit")
        item(edit, "Undo", NSSelectorFromString("undo:"), "z")
        item(edit, "Redo", NSSelectorFromString("redo:"), "z", modifiers: [.shift, .command])
        edit.addItem(.separator())
        item(edit, "Cut", NSSelectorFromString("cut:"), "x")
        item(edit, "Copy", NSSelectorFromString("copy:"), "c")
        item(edit, "Paste", NSSelectorFromString("paste:"), "v")
        item(edit, "Select All", NSSelectorFromString("selectAll:"), "a")

        let view = menu("View")
        item(view, "Reload", #selector(command(_:)), "r", value: "reload")
        item(view, "Actual Size", #selector(command(_:)), "0", value: "reset")
        item(view, "Zoom In", #selector(command(_:)), "=", value: "larger")
        item(view, "Zoom Out", #selector(command(_:)), "-", value: "smaller")
        view.addItem(.separator())
        item(view, "Toggle Full Screen", #selector(NSWindow.toggleFullScreen(_:)), "f", modifiers: [.control, .command])

        let go = menu("Go")
        item(go, "Back", #selector(command(_:)), "[", value: "back")
        item(go, "Forward", #selector(command(_:)), "]", value: "forward")
        go.addItem(.separator())
        item(go, "Quick Switch…", #selector(command(_:)), "p", value: "quick-switch")
        item(go, "Relay Agent", #selector(command(_:)), "k", value: "relay")
        go.addItem(.separator())
        let destinations = [
            ("Overview", "#overview"), ("Direct Agent", "#direct"), ("Relay Agent Page", "#relay"),
            ("Projects", "#projects"), ("All Tasks", "#tasks"), ("Task Deck", "#deck"),
            ("Approval Inbox", "#inbox"), ("Repositories", "#repositories"), ("Agents", "#agents"),
            ("Memory", "#memory"), ("Storage", "#storage")
        ]
        for (i, destination) in destinations.enumerated() {
            item(go, destination.0, #selector(command(_:)), i < 9 ? String(i + 1) : "", value: destination.1)
        }
        let windows = menu("Window")
        item(windows, "Minimize", #selector(NSWindow.performMiniaturize(_:)), "m")
        item(windows, "Zoom", #selector(NSWindow.performZoom(_:)))
        NSApp.windowsMenu = windows
    }

    @objc private func command(_ item: NSMenuItem) {
        guard let value = item.representedObject as? String else { return }
        switch value {
        case "reload": web.reload()
        case "back": if web.canGoBack { web.goBack() }
        case "forward": if web.canGoForward { web.goForward() }
        case "larger": web.pageZoom = min(2.5, web.pageZoom + 0.1)
        case "smaller": web.pageZoom = max(0.5, web.pageZoom - 0.1)
        case "reset": web.pageZoom = 1
        default:
            guard let url = web.url, isLocal(url) else { return }
            // Only constants from installMenus reach this bridge.
            let script = value.hasPrefix("#")
                ? "if (!document.querySelector('dialog[open]')) location.hash = '\(value)'"
                : "window.dispatchEvent(new CustomEvent('relay-desktop',{detail:'\(value)'}))"
            web.evaluateJavaScript(script)
        }
    }

    private func isLocal(_ url: URL) -> Bool {
        url.scheme == origin.scheme && url.host == origin.host && url.port == origin.port &&
            url.user == nil && url.password == nil
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard let url = action.request.url else { return decisionHandler(.cancel) }
        let blob = url.scheme == "blob" && URL(string: String(url.absoluteString.dropFirst(5))).map(isLocal) == true
        if action.shouldPerformDownload && (blob || isLocal(url)) {
            return decisionHandler(smoke ? .cancel : .download)
        }
        if isLocal(url) {
            if action.targetFrame == nil {
                decisionHandler(.cancel)
                webView.load(action.request)
            } else {
                decisionHandler(.allow)
            }
            return
        }
        decisionHandler(.cancel)
        if !smoke && action.navigationType == .linkActivated && action.sourceFrame.isMainFrame &&
            ["https", "http", "mailto"].contains(url.scheme ?? "") {
            NSWorkspace.shared.open(url)
        }
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        downloads[ObjectIdentifier(download)] = download
        download.delegate = self
    }

    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse,
                  suggestedFilename: String, completionHandler: @escaping (URL?) -> Void) {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = (suggestedFilename as NSString).lastPathComponent
        panel.beginSheetModal(for: window) { result in
            let destination = result == .OK ? panel.url : nil
            if destination == nil { self.downloads.removeValue(forKey: ObjectIdentifier(download)) }
            completionHandler(destination)
        }
    }

    func downloadDidFinish(_ download: WKDownload) {
        downloads.removeValue(forKey: ObjectIdentifier(download))
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        guard downloads.removeValue(forKey: ObjectIdentifier(download)) != nil else { return }
        NSAlert(error: error).beginSheetModal(for: window)
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        guard !smoke else { return completionHandler(nil) }
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.canChooseFiles = !parameters.allowsDirectories
        panel.beginSheetModal(for: window) { result in completionHandler(result == .OK ? panel.urls : nil) }
    }

    private func dialog(_ message: String) -> NSAlert {
        let alert = NSAlert()
        alert.messageText = "Relay"
        alert.informativeText = message
        alert.addButton(withTitle: "OK")
        return alert
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        guard !smoke else { return completionHandler() }
        dialog(message).beginSheetModal(for: window) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        guard !smoke else { return completionHandler(false) }
        let alert = dialog(message)
        alert.addButton(withTitle: "Cancel").keyEquivalent = "\u{1b}"
        alert.beginSheetModal(for: window) { result in completionHandler(result == .alertFirstButtonReturn) }
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String,
                 defaultText: String?, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (String?) -> Void) {
        guard !smoke else { return completionHandler(nil) }
        let alert = dialog(prompt)
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 300, height: 26))
        field.stringValue = defaultText ?? ""
        alert.accessoryView = field
        alert.window.initialFirstResponder = field
        alert.addButton(withTitle: "Cancel").keyEquivalent = "\u{1b}"
        alert.beginSheetModal(for: window) { result in
            completionHandler(result == .alertFirstButtonReturn ? field.stringValue : nil)
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard smoke, !checkingRender else { return }
        checkingRender = true
        checkRender()
    }

    private func checkRender() {
        let script = """
            (() => {
              const root = document.querySelector('#root') || document.body;
              const ready = root.querySelector('.topbar-actions button[aria-label="New task"]:enabled');
              return document.readyState === 'complete' && !!ready && ready.getBoundingClientRect().width > 0;
            })()
            """
        web.evaluateJavaScript(script) { result, error in
            if let error { return self.fail(error.localizedDescription) }
            if result as? Bool == true {
                print("RelayWindow WebKit smoke test passed")
                NSApp.terminate(nil)
            } else {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.2) { self.checkRender() }
            }
        }
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        if (error as NSError).code != NSURLErrorCancelled { fail(error.localizedDescription) }
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        if (error as NSError).code != NSURLErrorCancelled { fail(error.localizedDescription) }
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        fail("The workspace view stopped. Reload Relay to reconnect.")
    }

    private func fail(_ message: String) {
        if smoke {
            FileHandle.standardError.write(Data("RelayWindow: \(message)\n".utf8))
            exit(1)
        }
        guard !handlingFailure else { return }
        handlingFailure = true
        let alert = NSAlert()
        alert.messageText = "Couldn’t display Relay"
        alert.informativeText = message
        alert.addButton(withTitle: "Retry")
        alert.addButton(withTitle: "Close")
        alert.beginSheetModal(for: window) { result in
            self.handlingFailure = false
            if result == .alertFirstButtonReturn {
                self.web.load(URLRequest(url: self.origin))
            } else {
                self.window.close()
            }
        }
    }
}

MainActor.assumeIsolated {
    let arguments = Array(CommandLine.arguments.dropFirst())
    if arguments.count == 2 && arguments[0] == "--error" {
        NSApplication.shared.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = "Couldn’t start Relay"
        alert.informativeText = arguments[1]
        alert.alertStyle = .critical
        alert.runModal()
        exit(1)
    }
    let smoke = arguments.first == "--smoke-test"
    guard arguments.count == (smoke ? 2 : 1), let target = arguments.last, let origin = URL(string: target),
          origin.scheme == "http", origin.host == "127.0.0.1", let port = origin.port,
          (1...65535).contains(port), origin.user == nil, origin.password == nil,
          origin.query == nil, origin.fragment == nil, ["", "/"].contains(origin.path) else {
        FileHandle.standardError.write(Data("RelayWindow requires a local Relay URL.\n".utf8))
        exit(2)
    }
    let application = NSApplication.shared
    let delegate = RelayWindow(origin: origin, smoke: smoke)
    application.setActivationPolicy(smoke ? .prohibited : .regular)
    application.delegate = delegate
    withExtendedLifetime(delegate) { application.run() }
}

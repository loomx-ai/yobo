import AppKit

// Launch Services attributes Local Network requests to the app instead of
// the terminal. Keep the dev environment out of command-line arguments.
let config = NSWorkspace.OpenConfiguration()
config.createsNewApplicationInstance = true
config.addsToRecentItems = false
config.arguments = Array(CommandLine.arguments.dropFirst(2))
config.environment = ProcessInfo.processInfo.environment
let url = URL(fileURLWithPath: CommandLine.arguments[1])
var desktop: NSRunningApplication?
var terminated: NSKeyValueObservation?
var stopping = false
let signals = [SIGINT, SIGTERM, SIGHUP].map { number -> DispatchSourceSignal in
    signal(number, SIG_IGN)
    let source = DispatchSource.makeSignalSource(signal: number, queue: .main)
    source.setEventHandler {
        stopping = true
        desktop?.terminate()
    }
    source.resume()
    return source
}
NSWorkspace.shared.openApplication(at: url, configuration: config) { app, error in
    DispatchQueue.main.async {
        guard let app else {
            FileHandle.standardError.write(Data(((error?.localizedDescription ?? "Could not launch Yobo") + "\n").utf8))
            exit(1)
        }
        desktop = app
        terminated = app.observe(\.isTerminated, options: [.initial, .new]) { running, _ in
            if running.isTerminated { exit(0) }
        }
        if stopping { app.terminate() }
    }
}
RunLoop.main.run()

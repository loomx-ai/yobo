import AppKit
import CoreGraphics
import Foundation

// Only inspect windows of the application installed by this disposable job.
let installed = URL(fileURLWithPath: "/Applications/Yobo.app").resolvingSymlinksInPath()
for _ in 0..<90 {
    let apps = NSRunningApplication.runningApplications(withBundleIdentifier: "ai.loomx.yobo")
    if let app = apps.first(where: { $0.isFinishedLaunching && $0.bundleURL?.resolvingSymlinksInPath().path == installed.path }) {
        let windows = CGWindowListCopyWindowInfo(.optionOnScreenOnly, kCGNullWindowID) as? [[String: Any]] ?? []
        let visible = windows.contains { item in
            guard (item[kCGWindowOwnerPID as String] as? NSNumber)?.int32Value == app.processIdentifier,
                  (item[kCGWindowLayer as String] as? NSNumber)?.intValue == 0,
                  let bounds = item[kCGWindowBounds as String] as? [String: NSNumber] else { return false }
            return (bounds["Width"]?.intValue ?? 0) >= 400 && (bounds["Height"]?.intValue ?? 0) >= 300
        }
        if visible {
            print("The automatically relaunched Yobo process has an on-screen application window")
            exit(0)
        }
    }
    Thread.sleep(forTimeInterval: 0.5)
}
print("The upgraded application did not show a window")
exit(1)

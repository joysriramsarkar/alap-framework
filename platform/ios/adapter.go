// Package ios implements the Alap platform adapter for iOS.
//
// GenerateProject emits a complete XcodeGen project description (project.yml)
// plus a Swift/UIKit host, an Objective-C bridge, the embedded NABC asset and
// an Info.plist. The generated app is a compileable simulator scaffold: the
// bridge deliberately returns an empty UI document and does NOT execute NABC
// bytecode or render a real NilLang UI. See .github/workflows/ios.yml for the
// xcodebuild (simulator, unsigned) gate and docs/PLATFORMS.md for the pending
// native-runtime work.
package ios

import (
	"fmt"
	"os"
	"path/filepath"
)

// Adapter handles generating the iOS project structure.
type Adapter struct {
	MinVersion string // "16.0"
	BundleID   string
	AppName    string
}

func New() *Adapter {
	return &Adapter{
		MinVersion: "16.0",
		BundleID:   "io.alap.app",
		AppName:    "AlapApp",
	}
}

// GenerateProject builds an XcodeGen-compatible iOS application scaffold under
// outputDir/ios/<AppName>. project.yml lives at the output root so
// `xcodegen generate` can be run from outputDir.
func (a *Adapter) GenerateProject(outputDir string, bytecode []byte) error {
	iosDir := filepath.Join(outputDir, "ios")
	srcDir := filepath.Join(iosDir, a.AppName)
	sourcesDir := filepath.Join(srcDir, "Sources")
	assetsDir := filepath.Join(srcDir, "Assets")

	dirs := []string{outputDir, iosDir, srcDir, sourcesDir, assetsDir}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("failed creating directory %s: %w", d, err)
		}
	}

	// 1. AlapViewController.swift — native host. NABC execution is not wired;
	// the scaffold bridge returns an empty UI document.
	viewControllerSwift := `// AlapViewController.swift — iOS Native Host for Alap
//
// SCAFFOLD ONLY: this host builds and runs, but it does not execute the
// bundled main.nabc bytecode or render a NilLang UI yet. AlapBridge returns
// an empty UI document and the fallback UIKit view is shown instead.
import UIKit
import Metal
import QuartzCore

public class AlapViewController: UIViewController {

    private var stackView: UIStackView!
    private var scrollView: UIScrollView!

    public override func viewDidLoad() {
        super.viewDidLoad()
        setupUI()
        loadAndRenderAlapApp()
    }

    private func setupUI() {
        view.backgroundColor = UIColor(red: 0.96, green: 0.96, blue: 0.97, alpha: 1.0)

        scrollView = UIScrollView(frame: view.bounds)
        scrollView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(scrollView)

        stackView = UIStackView()
        stackView.axis = .vertical
        stackView.alignment = .center
        stackView.distribution = .fill
        stackView.spacing = 16
        stackView.translatesAutoresizingMaskIntoConstraints = false

        scrollView.addSubview(stackView)
        NSLayoutConstraint.activate([
            stackView.topAnchor.constraint(equalTo: scrollView.topAnchor, constant: 64),
            stackView.leadingAnchor.constraint(equalTo: scrollView.leadingAnchor, constant: 24),
            stackView.trailingAnchor.constraint(equalTo: scrollView.trailingAnchor, constant: -24),
            stackView.bottomAnchor.constraint(equalTo: scrollView.bottomAnchor, constant: -64),
            stackView.widthAnchor.constraint(equalTo: scrollView.widthAnchor, constant: -48)
        ])
    }

    private func loadAndRenderAlapApp() {
        // The NABC asset must be present in the app bundle. We only verify its
        // presence here; executing it is pending the canonical NilLang bridge.
        if Bundle.main.url(forResource: "main", withExtension: "nabc") == nil {
            NSLog("Alap iOS scaffold: main.nabc missing from bundle")
        }

        // Scaffold-only Objective-C bridge: returns "{}" (empty UI document).
        let uiJSON = AlapBridge.uiJSON()
        NSLog("Alap iOS scaffold bridge UI JSON: \(uiJSON) (NABC execution pending)")

        renderFallbackUI()
        AlapAccessibility.announce("Alap scaffold shown. Native runtime not connected.")
    }

    private func renderFallbackUI() {
        let titleLabel = UILabel()
        titleLabel.text = "Alap iOS Scaffold"
        titleLabel.font = UIFont.systemFont(ofSize: 24, weight: .bold)
        titleLabel.textColor = UIColor(red: 0.09, green: 0.42, blue: 1.0, alpha: 1.0)
        titleLabel.textAlignment = .center
        titleLabel.accessibilityIdentifier = "alap_scaffold_title"
        AlapAccessibility.describe(titleLabel, label: "Alap iOS Scaffold", hint: "Scaffold title")
        stackView.addArrangedSubview(titleLabel)

        let subtitleLabel = UILabel()
        subtitleLabel.text = "Scaffold UI — NABC runtime not connected"
        subtitleLabel.font = UIFont.systemFont(ofSize: 16, weight: .regular)
        subtitleLabel.textColor = .darkGray
        subtitleLabel.textAlignment = .center
        subtitleLabel.numberOfLines = 0
        subtitleLabel.accessibilityIdentifier = "alap_scaffold_fallback_status"
        AlapAccessibility.describe(
            subtitleLabel,
            label: "Scaffold UI. NABC runtime not connected.",
            hint: "Build-only scaffold. No NilLang UI is rendered."
        )
        stackView.addArrangedSubview(subtitleLabel)

        let button = UIButton(type: .system)
        button.setTitle("Tap Me!", for: .normal)
        button.setTitleColor(.white, for: .normal)
        button.backgroundColor = UIColor(red: 0.09, green: 0.42, blue: 1.0, alpha: 1.0)
        button.layer.cornerRadius = 8
        button.contentEdgeInsets = UIEdgeInsets(top: 12, left: 24, bottom: 12, right: 24)
        button.addTarget(self, action: #selector(handleButtonTap), for: .touchUpInside)
        AlapAccessibility.describe(button, label: "Tap Me!", hint: "Scaffold button", traits: .button)
        stackView.addArrangedSubview(button)
    }

    @objc private func handleButtonTap() {
        let alert = UIAlertController(title: "Alap iOS", message: "Button tapped successfully!", preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "OK", style: .default))
        present(alert, animated: true)
    }
}
`

	// 1b. Sources/AlapAccessibility.swift — native accessibility hooks for the
	// scaffold. This wraps UIKit accessibility APIs; it is not a full Alap
	// runtime accessibility bridge and does not translate NilLang semantics.
	accessibilitySwift := `// AlapAccessibility.swift — native accessibility hooks for the generated Alap iOS scaffold.
//
// SCAFFOLD ONLY: these helpers wrap UIKit accessibility APIs so the fallback
// screen can expose a label and post announcements. They are NOT a full Alap
// runtime accessibility bridge: the scaffold does not render the Alap/NilLang
// semantic tree or translate ui/a11y roles and live regions yet.
import UIKit

enum AlapAccessibility {

    /// Mirrors the ui/a11y.LivePoliteness values used by the Alap framework.
    static let polite = "polite"
    static let assertive = "assertive"

    /// Posts a VoiceOver announcement.
    ///
    /// UIKit exposes no public announcement-priority API, so .announcement is
    /// used for both polite and assertive text. The assertive flag is kept for
    /// parity with ui/a11y.LiveAssertive and future platform support; it does
    /// not currently change delivery. .screenChanged is deliberately avoided
    /// because it also moves accessibility focus.
    static func announce(_ text: String, assertive: Bool = false) {
        let message = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !message.isEmpty else { return }
        // Retain the parameter for ui/a11y parity even though UIKit has no
        // public politeness control for announcements.
        _ = assertive
        UIAccessibility.post(notification: .announcement, argument: message)
    }

    /// Marks a view as an accessibility element with a label and optional hint.
    ///
    /// traits defaults to .staticText for untyped views, which is correct for
    /// the fallback labels. Controls should pass their real trait such as
    /// .button.
    static func describe(
        _ view: UIView,
        label: String,
        hint: String? = nil,
        traits: UIAccessibilityTraits? = nil
    ) {
        view.isAccessibilityElement = true
        view.accessibilityLabel = label
        view.accessibilityHint = hint
        if let traits = traits {
            view.accessibilityTraits = traits
        } else if view.accessibilityTraits.isEmpty {
            view.accessibilityTraits = .staticText
        }
    }
}
`

	// 2. AppDelegate.swift
	appDelegateSwift := `// AppDelegate.swift
import UIKit

@main
class AppDelegate: UIResponder, UIApplicationDelegate {
    var window: UIWindow?

    func application(_ application: UIApplication, didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {
        window = UIWindow(frame: UIScreen.main.bounds)
        window?.rootViewController = AlapViewController()
        window?.makeKeyAndVisible()
        return true
    }
}
`

	// 3. AlapBridge.h — scaffold-only Objective-C bridge.
	bridgeH := `/* AlapBridge.h — SCAFFOLD-ONLY iOS Objective-C bridge.
 *
 * This bridge exists so the generated Xcode target has a real, linkable
 * Objective-C component. It returns an empty UI document ("{}") and does NOT
 * execute NABC bytecode or render a NilLang UI. Replace it with the canonical
 * NilLang mobile bridge when the native runtime is available.
 */
#pragma once
#import <Foundation/Foundation.h>

NS_ASSUME_NONNULL_BEGIN

@interface AlapBridge : NSObject
+ (void)initializeRuntime;
+ (void)dispatchTouchAtX:(float)x y:(float)y;
+ (NSString *)uiJSON;
@end

NS_ASSUME_NONNULL_END
`

	// 4. AlapBridge.m — no-op implementation of the scaffold bridge.
	bridgeM := `/* AlapBridge.m — SCAFFOLD-ONLY implementation.
 * No-op bridge: no NABC execution and no NilLang UI rendering.
 */
#import "AlapBridge.h"

@implementation AlapBridge

+ (void)initializeRuntime {
}

+ (void)dispatchTouchAtX:(float)x y:(float)y {
    (void)x;
    (void)y;
}

+ (NSString *)uiJSON {
    // Empty UI document. Real NABC rendering is not implemented yet.
    return @"{}";
}

@end
`

	// 5. Bridging header so Swift can call the scaffold bridge.
	bridgingHeader := `/* Alap-Bridging-Header.h — exposes the SCAFFOLD-ONLY bridge to Swift. */
#import "AlapBridge.h"
`

	// 6. Info.plist
	infoPlist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>en</string>
    <key>CFBundleDisplayName</key>
    <string>%s</string>
    <key>CFBundleExecutable</key>
    <string>$(EXECUTABLE_NAME)</string>
    <key>CFBundleIdentifier</key>
    <string>%s</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>%s</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>1.0.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
    <key>LSRequiresIPhoneOS</key>
    <true/>
    <key>UILaunchScreen</key>
    <dict/>
    <key>UIRequiredDeviceCapabilities</key>
    <array>
        <string>metal</string>
    </array>
    <key>UISupportedInterfaceOrientations</key>
    <array>
        <string>UIInterfaceOrientationPortrait</string>
        <string>UIInterfaceOrientationLandscapeLeft</string>
        <string>UIInterfaceOrientationLandscapeRight</string>
    </array>
    <key>UISupportedInterfaceOrientations~ipad</key>
    <array>
        <string>UIInterfaceOrientationPortrait</string>
        <string>UIInterfaceOrientationPortraitUpsideDown</string>
        <string>UIInterfaceOrientationLandscapeLeft</string>
        <string>UIInterfaceOrientationLandscapeRight</string>
    </array>
</dict>
</plist>
`, a.AppName, a.BundleID, a.AppName)

	// 7. project.yml — XcodeGen project description.
	projectYML := fmt.Sprintf(`# project.yml — generated by the Alap iOS adapter.
# Run `+"`xcodegen generate`"+` in this directory, then build with xcodebuild.
#
# SCAFFOLD ONLY: the generated app compiles and launches a fallback UIKit view;
# it does not execute NABC bytecode yet.
name: %s
options:
  bundleIdPrefix: io.alap
  deploymentTarget:
    iOS: "%s"
  createIntermediateGroups: true
  groupSortPosition: top
settings:
  base:
    SWIFT_VERSION: "5.0"
    IPHONEOS_DEPLOYMENT_TARGET: "%s"
    CLANG_ENABLE_MODULES: "YES"
    CODE_SIGNING_ALLOWED: "NO"
    CODE_SIGNING_REQUIRED: "NO"
targets:
  %s:
    type: application
    platform: iOS
    deploymentTarget: "%s"
    sources:
      - path: ios/%s
        excludes:
          - Info.plist
          - Sources
      - path: ios/%s/Sources
    settings:
      base:
        PRODUCT_NAME: %s
        PRODUCT_BUNDLE_IDENTIFIER: %s
        INFOPLIST_FILE: "$(SRCROOT)/ios/%s/Info.plist"
        GENERATE_INFOPLIST_FILE: "NO"
        SWIFT_OBJC_BRIDGING_HEADER: "$(SRCROOT)/ios/%s/Alap-Bridging-Header.h"
        HEADER_SEARCH_PATHS:
          - "$(SRCROOT)/ios/%s"
        TARGETED_DEVICE_FAMILY: "1,2"
    dependencies:
      - sdk: UIKit.framework
      - sdk: Metal.framework
      - sdk: QuartzCore.framework
schemes:
  %s:
    build:
      targets:
        %s: all
    run:
      config: Debug
    archive:
      config: Release
`, a.AppName, a.MinVersion, a.MinVersion, a.AppName, a.MinVersion, a.AppName,
		a.AppName, a.AppName, a.BundleID, a.AppName, a.AppName, a.AppName, a.AppName, a.AppName)

	fileMap := map[string]string{
		filepath.Join(srcDir, "AlapViewController.swift"):           viewControllerSwift,
		filepath.Join(srcDir, "Sources", "AlapAccessibility.swift"): accessibilitySwift,
		filepath.Join(srcDir, "AppDelegate.swift"):                  appDelegateSwift,
		filepath.Join(srcDir, "AlapBridge.h"):                       bridgeH,
		filepath.Join(srcDir, "AlapBridge.m"):                       bridgeM,
		filepath.Join(srcDir, "Alap-Bridging-Header.h"):             bridgingHeader,
		filepath.Join(srcDir, "Info.plist"):                         infoPlist,
		filepath.Join(outputDir, "project.yml"):                     projectYML,
	}

	for path, content := range fileMap {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			return fmt.Errorf("failed writing %s: %w", path, err)
		}
	}

	if len(bytecode) > 0 {
		assetPath := filepath.Join(assetsDir, "main.nabc")
		if err := os.WriteFile(assetPath, bytecode, 0644); err != nil {
			return fmt.Errorf("failed writing asset %s: %w", assetPath, err)
		}
	}

	return nil
}

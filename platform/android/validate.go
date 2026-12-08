package android

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	namespaceRe = regexp.MustCompile(`(?m)^\s*namespace\s*=\s*"([^"]+)"`)
	packageRe   = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z0-9_.]+)`)
	externalRe  = regexp.MustCompile(`external\s+fun\s+([A-Za-z0-9_]+)\s*\(`)
)

// runtimeSymbols are the C ABI functions declared in nilabi.h. Every one must
// be defined by the generated stub and referenced by the JNI bridge (create, run,
// get_ui_json, dispatch_touch) or by AlapActivity via JNI (destroy).
var runtimeSymbols = []string{
	"alap_runtime_create",
	"alap_runtime_destroy",
	"alap_runtime_run",
	"alap_runtime_dispatch_touch",
	"alap_runtime_get_ui_json",
}

// ValidateProject performs generated-project + JNI consistency checks without
// requiring an Android SDK. It checks the Gradle files, manifest, CMake/NDK
// wiring, JNI symbol names, the build-only runtime stub, assets, the
// instrumentation runner/test source and stable fallback test markers; a real
// Gradle/NDK/device build remains a separate toolchain gate.
func ValidateProject(root string) error {
	required := []string{
		"settings.gradle.kts",
		"build.gradle.kts",
		"gradle.properties",
		".gitignore",
		"gradle/wrapper/gradle-wrapper.properties",
		"app/build.gradle.kts",
		"app/proguard-rules.pro",
		"app/src/main/AndroidManifest.xml",
		"app/src/main/java/io/alap/app/AlapActivity.kt",
		"app/src/main/java/io/alap/app/AlapAccessibility.kt",
		"app/src/main/assets/main.nabc",
		"app/src/main/cpp/CMakeLists.txt",
		"app/src/main/cpp/alap_jni.c",
		"app/src/main/cpp/alap_runtime_stub.c",
		"app/src/main/cpp/nilabi.h",
		"app/src/main/res/values/strings.xml",
		"app/src/main/res/values/styles.xml",
		"app/src/main/res/drawable/ic_launcher.xml",
		"app/src/androidTest/java/io/alap/app/AlapActivityTest.kt",
	}
	for _, name := range required {
		full := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Stat(full)
		if err != nil {
			return fmt.Errorf("android: missing %s: %w", name, err)
		}
		if info.IsDir() {
			return fmt.Errorf("android: %s is a directory, expected a file", name)
		}
		if info.Size() == 0 {
			return fmt.Errorf("android: %s is empty", name)
		}
	}

	// local.properties is toolchain state (sdk.dir). The generator must never
	// emit it; .gitignore must keep a user/CI-created copy out of version control.
	assetInfo, err := os.Stat(filepath.Join(root, "app", "src", "main", "assets", "main.nabc"))
	if err != nil {
		return fmt.Errorf("android: reading main.nabc: %w", err)
	}
	if assetInfo.Size() == 0 {
		return fmt.Errorf("android: main.nabc asset is empty")
	}

	files := map[string]string{}
	read := func(name string) (string, error) {
		if text, ok := files[name]; ok {
			return text, nil
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return "", fmt.Errorf("android: reading %s: %w", name, err)
		}
		files[name] = string(raw)
		return files[name], nil
	}

	settings, err := read("settings.gradle.kts")
	if err != nil {
		return err
	}
	rootBuild, err := read("build.gradle.kts")
	if err != nil {
		return err
	}
	gradleProps, err := read("gradle.properties")
	if err != nil {
		return err
	}
	gitignore, err := read(".gitignore")
	if err != nil {
		return err
	}
	wrapperProps, err := read("gradle/wrapper/gradle-wrapper.properties")
	if err != nil {
		return err
	}
	appBuild, err := read("app/build.gradle.kts")
	if err != nil {
		return err
	}
	manifest, err := read("app/src/main/AndroidManifest.xml")
	if err != nil {
		return err
	}
	kotlinText, err := read("app/src/main/java/io/alap/app/AlapActivity.kt")
	if err != nil {
		return err
	}
	accessibilityText, err := read("app/src/main/java/io/alap/app/AlapAccessibility.kt")
	if err != nil {
		return err
	}
	cText, err := read("app/src/main/cpp/alap_jni.c")
	if err != nil {
		return err
	}
	stubText, err := read("app/src/main/cpp/alap_runtime_stub.c")
	if err != nil {
		return err
	}
	headerText, err := read("app/src/main/cpp/nilabi.h")
	if err != nil {
		return err
	}
	cmakeText, err := read("app/src/main/cpp/CMakeLists.txt")
	if err != nil {
		return err
	}
	stringsXML, err := read("app/src/main/res/values/strings.xml")
	if err != nil {
		return err
	}
	stylesXML, err := read("app/src/main/res/values/styles.xml")
	if err != nil {
		return err
	}
	iconXML, err := read("app/src/main/res/drawable/ic_launcher.xml")
	if err != nil {
		return err
	}
	androidTestText, err := read("app/src/androidTest/java/io/alap/app/AlapActivityTest.kt")
	if err != nil {
		return err
	}

	// Gradle namespace / Kotlin package / JNI prefix must all agree.
	nsMatch := namespaceRe.FindStringSubmatch(appBuild)
	if len(nsMatch) != 2 {
		return fmt.Errorf("android: app/build.gradle.kts has no android.namespace")
	}
	namespace := nsMatch[1]
	pkgMatch := packageRe.FindStringSubmatch(kotlinText)
	if len(pkgMatch) != 2 {
		return fmt.Errorf("android: AlapActivity.kt has no package declaration")
	}
	if pkgMatch[1] != namespace {
		return fmt.Errorf("android: Kotlin package %q does not match Gradle namespace %q", pkgMatch[1], namespace)
	}
	a11yPkgMatch := packageRe.FindStringSubmatch(accessibilityText)
	if len(a11yPkgMatch) != 2 {
		return fmt.Errorf("android: AlapAccessibility.kt has no package declaration")
	}
	if a11yPkgMatch[1] != namespace {
		return fmt.Errorf("android: AlapAccessibility.kt package %q does not match Gradle namespace %q", a11yPkgMatch[1], namespace)
	}
	jniPrefix := "Java_" + strings.ReplaceAll(namespace, ".", "_") + "_AlapActivity_"

	checks := []struct {
		name      string
		content   string
		substring string
	}{
		{"settings include :app", settings, `include(":app")`},
		{"settings plugin repos", settings, "google()"},

		{"root AGP plugin", rootBuild, `id("com.android.application")`},
		{"root AGP version", rootBuild, `id("com.android.application") version "8.7.3"`},
		{"root Kotlin version", rootBuild, `id("org.jetbrains.kotlin.android") version "2.0.21"`},
		{"root AGP apply false", rootBuild, "apply false"},

		{"gradle AndroidX", gradleProps, "android.useAndroidX=true"},
		{"gitignore local.properties", gitignore, "local.properties"},

		{"wrapper distribution URL", wrapperProps, "distributionUrl=https\\://services.gradle.org/distributions/gradle-8.9-bin.zip"},

		{"app AGP plugin", appBuild, `id("com.android.application")`},
		{"app Kotlin plugin", appBuild, `id("org.jetbrains.kotlin.android")`},
		{"app namespace", appBuild, `namespace = "` + namespace + `"`},
		{"app compileSdk", appBuild, "compileSdk = 35"},
		{"app minSdk", appBuild, "minSdk = 26"},
		{"app targetSdk", appBuild, "targetSdk = 35"},
		{"app NDK version", appBuild, `ndkVersion = "27.0.12077973"`},
		{"app CMake path", appBuild, `path = file("src/main/cpp/CMakeLists.txt")`},
		{"app CMake version", appBuild, `version = "3.22.1"`},
		{"app instrumentation runner", appBuild, `testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"`},
		{"app androidTest core", appBuild, `androidTestImplementation("androidx.test:core:1.6.1")`},
		{"app androidTest runner", appBuild, `androidTestImplementation("androidx.test:runner:1.6.2")`},
		{"app androidTest rules", appBuild, `androidTestImplementation("androidx.test:rules:1.6.1")`},
		{"app androidTest ext junit", appBuild, `androidTestImplementation("androidx.test.ext:junit:1.2.1")`},
		{"app androidTest espresso", appBuild, `androidTestImplementation("androidx.test.espresso:espresso-core:3.6.1")`},

		{"manifest application", manifest, "<application"},
		{"manifest activity", manifest, `android:name=".AlapActivity"`},
		{"manifest exported", manifest, `android:exported="true"`},
		{"manifest launcher action", manifest, "android.intent.action.MAIN"},
		{"manifest launcher category", manifest, "android.intent.category.LAUNCHER"},
		{"manifest theme", manifest, "@style/Theme.AlapApp"},
		{"manifest app label", manifest, `android:label=`},
		{"manifest icon", manifest, `android:icon="@drawable/ic_launcher"`},

		{"Kotlin library", kotlinText, `System.loadLibrary("alap_native")`},
		{"Kotlin asset", kotlinText, `assets.open(ASSET_NAME)`},
		{"Kotlin asset name", kotlinText, `ASSET_NAME = "main.nabc"`},
		{"Kotlin fallback message", kotlinText, "build-only stub"},
		{"Kotlin title marker", kotlinText, `const val TITLE_MARKER = "alap_scaffold_title"`},
		{"Kotlin fallback marker", kotlinText, `const val FALLBACK_MARKER = "alap_scaffold_fallback_status"`},
		{"Kotlin title tag", kotlinText, "tag = TITLE_MARKER"},
		{"Kotlin fallback tag", kotlinText, "tag = FALLBACK_MARKER"},
		{"Kotlin accessibility label", kotlinText, "FALLBACK_A11Y_LABEL"},
		{"Kotlin accessibility describe wiring", kotlinText, "AlapAccessibility.describe("},
		{"Kotlin accessibility announce wiring", kotlinText, "AlapAccessibility.announce("},

		{"accessibility scaffold label", accessibilityText, "SCAFFOLD ONLY"},
		{"accessibility object", accessibilityText, "object AlapAccessibility"},
		{"accessibility announce", accessibilityText, "AccessibilityEvent.TYPE_ANNOUNCEMENT"},
		{"accessibility fallback event", accessibilityText, "AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED"},
		{"accessibility enabled check", accessibilityText, "manager.isEnabled"},
		{"accessibility describe", accessibilityText, "fun describe(view: View, label: String, hint: String? = null)"},
		{"accessibility content description", accessibilityText, "contentDescription"},
		{"accessibility important flag", accessibilityText, "IMPORTANT_FOR_ACCESSIBILITY_YES"},
		{"accessibility live region helper", accessibilityText, "class AlapLiveRegion"},

		{"androidTest runner", androidTestText, "@RunWith(AndroidJUnit4::class)"},
		{"androidTest launches activity", androidTestText, "ActivityScenario.launch(AlapActivity::class.java)"},
		{"androidTest title marker", androidTestText, "AlapActivity.TITLE_MARKER"},
		{"androidTest fallback marker", androidTestText, "AlapActivity.FALLBACK_MARKER"},
		{"androidTest accessibility label", androidTestText, "AlapActivity.FALLBACK_A11Y_LABEL"},
		{"androidTest fallback text", androidTestText, "build-only stub"},

		{"JNI include nilabi", cText, `#include "nilabi.h"`},
		{"JNI runtime create", cText, "alap_runtime_create"},
		{"JNI runtime run", cText, "alap_runtime_run"},
		{"JNI runtime get UI", cText, "alap_runtime_get_ui_json"},
		{"JNI runtime touch", cText, "alap_runtime_dispatch_touch"},
		{"JNI runtime destroy", cText, "alap_runtime_destroy"},

		{"CMake library", cmakeText, "add_library(alap_native"},
		{"CMake JNI source", cmakeText, "alap_jni.c"},
		{"CMake stub source", cmakeText, "alap_runtime_stub.c"},
		{"CMake include dir", cmakeText, "target_include_directories(alap_native"},
		{"CMake log lib", cmakeText, "find_library(log-lib log)"},
		{"CMake link", cmakeText, "target_link_libraries(alap_native"},

		{"header NilContext", headerText, "typedef void* NilContext;"},
		{"stub scaffold warning", stubText, "SCAFFOLD ONLY"},
		{"strings app_name", stringsXML, `name="app_name"`},
		{"styles theme", stylesXML, `name="Theme.AlapApp"`},
		{"launcher icon vector", iconXML, "<vector"},
	}

	for _, check := range checks {
		if !strings.Contains(check.content, check.substring) {
			return fmt.Errorf("android: %s check failed; missing %q", check.name, check.substring)
		}
	}

	// Accessibility hooks use in-process platform APIs only; they must not
	// require a privileged accessibility-service permission.
	for _, forbidden := range []string{"BIND_ACCESSIBILITY_SERVICE", "android.permission.ACCESSIBILITY"} {
		if strings.Contains(manifest, forbidden) {
			return fmt.Errorf("android: AndroidManifest.xml must not require %q", forbidden)
		}
	}

	// Every runtime symbol must be declared and stub-defined.
	for _, symbol := range runtimeSymbols {
		if !strings.Contains(headerText, symbol) {
			return fmt.Errorf("android: nilabi.h missing runtime declaration %q", symbol)
		}
		if !regexp.MustCompile(`(?m)^\s*[A-Za-z_][A-Za-z0-9_ *]*\b` + regexp.QuoteMeta(symbol) + `\s*\(`).MatchString(stubText) {
			return fmt.Errorf("android: alap_runtime_stub.c missing definition for %q", symbol)
		}
	}

	// Every Kotlin external method needs a matching JNI export with the exact
	// Java_<package>_<class>_<method> name. This catches stale symbol names.
	externals := externalRe.FindAllStringSubmatch(kotlinText, -1)
	if len(externals) == 0 {
		return fmt.Errorf("android: AlapActivity.kt declares no external functions")
	}
	seen := map[string]bool{}
	for _, match := range externals {
		method := match[1]
		seen[method] = true
		want := jniPrefix + method
		if !strings.Contains(cText, want) {
			return fmt.Errorf("android: JNI export %q missing for Kotlin external fun %s", want, method)
		}
	}
	for _, method := range []string{"alapInit", "alapLoadBytecode", "alapGetUIJSON", "alapDispatchTouch", "alapDestroy"} {
		if !seen[method] {
			return fmt.Errorf("android: AlapActivity.kt missing external fun %s", method)
		}
	}

	// Guard against a stale ABI prefix anywhere in the generated text files.
	if err := rejectStaleABIPrefix(root); err != nil {
		return err
	}

	return nil
}

// rejectStaleABIPrefix scans generated text files (skipping bytecode assets and
// Gradle/build caches) for the retired nilx_ prefix.
func rejectStaleABIPrefix(root string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".gradle", "build", ".idea":
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".nabc", ".so", ".jar", ".apk", ".a":
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > 2<<20 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte("nilx_")) {
			rel, _ := filepath.Rel(root, path)
			return fmt.Errorf("android: stale nilx_ ABI prefix in %s", filepath.ToSlash(rel))
		}
		return nil
	})
}

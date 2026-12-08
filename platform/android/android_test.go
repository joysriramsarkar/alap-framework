package android

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func generateTestProject(t *testing.T, bytecode []byte) string {
	t.Helper()
	tempDir := t.TempDir()
	if err := New().GenerateProject(tempDir, bytecode); err != nil {
		t.Fatalf("GenerateProject failed: %v", err)
	}
	return tempDir
}

func readGenerated(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	return string(raw)
}

func TestAndroidProjectGeneratorStaticToolchainConsistency(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	if err := ValidateProject(tempDir); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidProjectGenerator(t *testing.T) {
	bytecode := []byte("NABC_ANDROID_TEST_BYTECODE")
	tempDir := generateTestProject(t, bytecode)

	settings := readGenerated(t, tempDir, "settings.gradle.kts")
	if !strings.Contains(settings, `include(":app")`) {
		t.Errorf("expected settings.gradle.kts with :app include, got: %s", settings)
	}

	activity := readGenerated(t, tempDir, "app/src/main/java/io/alap/app/AlapActivity.kt")
	if !strings.Contains(activity, "class AlapActivity") {
		t.Errorf("expected AlapActivity.kt generated, got: %s", activity)
	}

	assetNabc := readGenerated(t, tempDir, "app/src/main/assets/main.nabc")
	if assetNabc != string(bytecode) {
		t.Errorf("expected main.nabc in assets matching bytecode")
	}
}

func TestGeneratedScaffoldIncludesBuildFilesAndRuntimeStub(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))

	files := []string{
		"build.gradle.kts",
		"gradle.properties",
		"gradle/wrapper/gradle-wrapper.properties",
		".gitignore",
		"app/build.gradle.kts",
		"app/proguard-rules.pro",
		"app/src/main/AndroidManifest.xml",
		"app/src/main/cpp/CMakeLists.txt",
		"app/src/main/cpp/alap_jni.c",
		"app/src/main/cpp/alap_runtime_stub.c",
		"app/src/main/cpp/nilabi.h",
		"app/src/main/res/values/strings.xml",
		"app/src/main/res/values/styles.xml",
		"app/src/main/res/drawable/ic_launcher.xml",
	}
	for _, name := range files {
		if info, err := os.Stat(filepath.Join(tempDir, filepath.FromSlash(name))); err != nil {
			t.Errorf("expected generated file %s: %v", name, err)
		} else if info.Size() == 0 {
			t.Errorf("generated file %s is empty", name)
		}
	}

	stub := readGenerated(t, tempDir, "app/src/main/cpp/alap_runtime_stub.c")
	for _, symbol := range runtimeSymbols {
		if !strings.Contains(stub, symbol) {
			t.Errorf("runtime stub missing symbol %s", symbol)
		}
	}
	if !strings.Contains(stub, "SCAFFOLD ONLY") {
		t.Error("runtime stub must be clearly labelled as scaffold-only")
	}

	cmake := readGenerated(t, tempDir, "app/src/main/cpp/CMakeLists.txt")
	if !strings.Contains(cmake, "alap_runtime_stub.c") {
		t.Error("CMakeLists.txt must compile alap_runtime_stub.c")
	}

	wrapper := readGenerated(t, tempDir, "gradle/wrapper/gradle-wrapper.properties")
	if !strings.Contains(wrapper, "gradle-8.9-bin.zip") {
		t.Errorf("expected pinned Gradle 8.9 distribution, got %s", wrapper)
	}
}

func TestGeneratedProjectOmitsLocalProperties(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	if _, err := os.Stat(filepath.Join(tempDir, "local.properties")); !os.IsNotExist(err) {
		t.Fatalf("local.properties must be CI-generated, not part of the scaffold (err=%v)", err)
	}
}

func TestGeneratedProjectHasNoStaleNilxPrefix(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	var found []string
	_ = filepath.WalkDir(tempDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if filepath.Ext(path) == ".nabc" {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr == nil && strings.Contains(string(raw), "nilx_") {
			rel, _ := filepath.Rel(tempDir, path)
			found = append(found, rel)
		}
		return nil
	})
	if len(found) > 0 {
		t.Fatalf("generated project contains stale nilx_ prefix in %v", found)
	}
}

func TestGeneratedJNIExportsMatchKotlinExternals(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	kotlin := readGenerated(t, tempDir, "app/src/main/java/io/alap/app/AlapActivity.kt")
	jni := readGenerated(t, tempDir, "app/src/main/cpp/alap_jni.c")

	matches := externalRe.FindAllStringSubmatch(kotlin, -1)
	if len(matches) == 0 {
		t.Fatal("no Kotlin external functions found")
	}
	for _, match := range matches {
		want := "Java_io_alap_app_AlapActivity_" + match[1]
		if !strings.Contains(jni, want) {
			t.Errorf("missing JNI export %s", want)
		}
	}
	if !strings.Contains(kotlin, `System.loadLibrary("alap_native")`) {
		t.Error("Kotlin activity must load libalap_native")
	}
}

func TestGenerateProjectWithEmptyBytecodeStillWritesAsset(t *testing.T) {
	tempDir := generateTestProject(t, nil)
	info, err := os.Stat(filepath.Join(tempDir, "app", "src", "main", "assets", "main.nabc"))
	if err != nil {
		t.Fatalf("expected main.nabc for empty bytecode: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("main.nabc must not be empty")
	}
	if err := ValidateProject(tempDir); err != nil {
		t.Fatalf("empty-bytecode scaffold should validate: %v", err)
	}
}

func TestValidateProjectRejectsMissingRuntimeSymbol(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "src", "main", "cpp", "alap_runtime_stub.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw), "alap_runtime_dispatch_touch", "alap_runtime_dispatch_touch_removed", 1)
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded after removing a runtime symbol from the stub")
	}
}

func TestValidateProjectRejectsMissingStub(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	if err := os.Remove(filepath.Join(tempDir, "app", "src", "main", "cpp", "alap_runtime_stub.c")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without alap_runtime_stub.c")
	}
}

func TestValidateProjectRejectsMissingAsset(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	if err := os.Remove(filepath.Join(tempDir, "app", "src", "main", "assets", "main.nabc")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without main.nabc")
	}
}

func TestValidateProjectRejectsNilxPrefix(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "src", "main", "cpp", "alap_jni.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, []byte("\n// stale nilx_create symbol\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded with stale nilx_ prefix")
	}
}

func TestGeneratedGitignoreExcludesLocalProperties(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	gitignore := readGenerated(t, tempDir, ".gitignore")
	if !strings.Contains(gitignore, "local.properties") {
		t.Fatal(".gitignore must exclude local.properties (toolchain/CI supplies sdk.dir)")
	}
	// Toolchain-created local.properties is ignored, not part of the scaffold,
	// and must not break validation after Android Studio or CI writes it.
	if err := os.WriteFile(filepath.Join(tempDir, "local.properties"), []byte("sdk.dir=/tmp/android-sdk\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err != nil {
		t.Fatalf("toolchain local.properties should be allowed: %v", err)
	}
}

func TestGeneratedScaffoldIncludesInstrumentedTest(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))

	appBuild := readGenerated(t, tempDir, "app/build.gradle.kts")
	for _, want := range []string{
		`testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"`,
		`androidTestImplementation("androidx.test:core:1.6.1")`,
		`androidTestImplementation("androidx.test:runner:1.6.2")`,
		`androidTestImplementation("androidx.test:rules:1.6.1")`,
		`androidTestImplementation("androidx.test.ext:junit:1.2.1")`,
		`androidTestImplementation("androidx.test.espresso:espresso-core:3.6.1")`,
	} {
		if !strings.Contains(appBuild, want) {
			t.Errorf("app/build.gradle.kts missing %q", want)
		}
	}

	testSource := readGenerated(t, tempDir, "app/src/androidTest/java/io/alap/app/AlapActivityTest.kt")
	for _, want := range []string{
		"@RunWith(AndroidJUnit4::class)",
		"ActivityScenario.launch(AlapActivity::class.java)",
		"AlapActivity.TITLE_MARKER",
		"AlapActivity.FALLBACK_MARKER",
		"build-only stub",
	} {
		if !strings.Contains(testSource, want) {
			t.Errorf("AlapActivityTest.kt missing %q", want)
		}
	}

	activity := readGenerated(t, tempDir, "app/src/main/java/io/alap/app/AlapActivity.kt")
	for _, want := range []string{
		`const val TITLE_MARKER = "alap_scaffold_title"`,
		`const val FALLBACK_MARKER = "alap_scaffold_fallback_status"`,
		"tag = TITLE_MARKER",
		"tag = FALLBACK_MARKER",
	} {
		if !strings.Contains(activity, want) {
			t.Errorf("AlapActivity.kt missing stable test marker %q", want)
		}
	}
}

func TestValidateProjectRejectsMissingInstrumentedTest(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	if err := os.Remove(filepath.Join(tempDir, "app", "src", "androidTest", "java", "io", "alap", "app", "AlapActivityTest.kt")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without the instrumented test source")
	}
}

func TestValidateProjectRejectsMissingInstrumentationRunner(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "build.gradle.kts")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw),
		`testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"`,
		`// runner removed`, 1)
	if broken == string(raw) {
		t.Fatal("test fixture did not contain the instrumentation runner line")
	}
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without testInstrumentationRunner")
	}
}

func TestValidateProjectRejectsMissingAndroidTestDependency(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "build.gradle.kts")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw),
		`androidTestImplementation("androidx.test.espresso:espresso-core:3.6.1")`,
		`// espresso removed`, 1)
	if broken == string(raw) {
		t.Fatal("test fixture did not contain the espresso dependency line")
	}
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without an androidTest espresso dependency")
	}
}

func TestValidateProjectRejectsMissingFallbackMarker(t *testing.T) {
	tempDir := generateTestProject(t, []byte("NABC"))
	path := filepath.Join(tempDir, "app", "src", "main", "java", "io", "alap", "app", "AlapActivity.kt")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw), "tag = FALLBACK_MARKER", "// marker removed", 1)
	if broken == string(raw) {
		t.Fatal("test fixture did not contain the fallback marker assignment")
	}
	if err := os.WriteFile(path, []byte(broken), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProject(tempDir); err == nil {
		t.Fatal("ValidateProject succeeded without the stable fallback marker")
	}
}

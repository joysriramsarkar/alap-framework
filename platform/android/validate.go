package android

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateProject performs generated-project + JNI consistency checks without
// requiring an Android SDK. It checks names, symbols, ABI prefix and assets;
// real Gradle/NDK/device validation remains a separate toolchain gate.
func ValidateProject(root string) error {
	required := []string{"settings.gradle.kts", "app/build.gradle.kts", "app/src/main/java/io/alap/app/AlapActivity.kt", "app/src/main/assets/main.nabc", "app/src/main/cpp/alap_jni.c", "app/src/main/cpp/CMakeLists.txt"}
	for _, name := range required {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err != nil {
			return fmt.Errorf("android: missing %s: %w", name, err)
		} else if info.IsDir() {
			return fmt.Errorf("android: %s is directory", name)
		}
	}
	kotlin, err := os.ReadFile(filepath.Join(root, "app", "src", "main", "java", "io", "alap", "app", "AlapActivity.kt"))
	if err != nil {
		return err
	}
	cSource, err := os.ReadFile(filepath.Join(root, "app", "src", "main", "cpp", "alap_jni.c"))
	if err != nil {
		return err
	}
	cmake, err := os.ReadFile(filepath.Join(root, "app", "src", "main", "cpp", "CMakeLists.txt"))
	if err != nil {
		return err
	}
	kotlinText, cText, cmakeText := string(kotlin), string(cSource), string(cmake)
	checks := []struct{ name, content, substring string }{{"Kotlin library", kotlinText, `System.loadLibrary("alap_native")`}, {"Kotlin alapInit", kotlinText, "alapInit"}, {"Kotlin alapLoadBytecode", kotlinText, "alapLoadBytecode"}, {"Kotlin alapGetUIJSON", kotlinText, "alapGetUIJSON"}, {"Kotlin alapDispatchTouch", kotlinText, "alapDispatchTouch"}, {"JNI package/class", cText, "Java_io_alap_app_AlapActivity_"}, {"JNI alapInit", cText, "Java_io_alap_app_AlapActivity_alapInit"}, {"JNI alapLoadBytecode", cText, "Java_io_alap_app_AlapActivity_alapLoadBytecode"}, {"JNI alapGetUIJSON", cText, "Java_io_alap_app_AlapActivity_alapGetUIJSON"}, {"JNI alapDispatchTouch", cText, "Java_io_alap_app_AlapActivity_alapDispatchTouch"}, {"runtime create", cText, "alap_runtime_create"}, {"runtime run", cText, "alap_runtime_run"}, {"CMake library", cmakeText, "add_library(alap_native"}, {"CMake JNI", cmakeText, "alap_jni.c"}}
	for _, check := range checks {
		if !strings.Contains(check.content, check.substring) {
			return fmt.Errorf("android: %s check failed; missing %q", check.name, check.substring)
		}
	}
	if strings.Contains(cText, "nilx_") || strings.Contains(cmakeText, "nilx_") || strings.Contains(kotlinText, "nilx_") {
		return fmt.Errorf("android: stale nilx_ ABI prefix")
	}
	return nil
}

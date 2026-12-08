// Package android implements the Alap platform adapter for Android.
//
// GenerateProject emits a complete Gradle/Android Studio project scaffold with
// a JNI bridge, a build-only native runtime stub, and an instrumented smoke
// test. The generated APK compiles and installs, but it is a scaffold:
// alap_runtime_stub.c deliberately does not execute NABC bytecode or render a
// real NilLang UI. The instrumented test only asserts that the scaffold
// activity launches and shows its explicit fallback message. See
// docs/PLATFORMS.md for the remaining native-runtime work.
package android

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
)

// Adapter handles generating Android project structure and native bindings.
type Adapter struct {
	MinSDK    int
	TargetSDK int
	PackageID string
	AppName   string
}

func New() *Adapter {
	return &Adapter{
		MinSDK:    26,
		TargetSDK: 35,
		PackageID: "io.alap.app",
		AppName:   "AlapApp",
	}
}

// GenerateProject builds a Gradle Android project scaffold. It intentionally
// does not write local.properties (the CI/user toolchain supplies sdk.dir) and
// does not ship a binary Gradle wrapper jar; gradle/wrapper/gradle-wrapper.properties
// lets `gradle wrapper` or gradle/actions/setup-gradle pin the distribution.
func (a *Adapter) GenerateProject(outputDir string, bytecode []byte) error {
	appDir := filepath.Join(outputDir, "app")
	srcMain := filepath.Join(appDir, "src", "main")
	javaPkgDir := filepath.Join(srcMain, "java", "io", "alap", "app")
	srcAndroidTest := filepath.Join(appDir, "src", "androidTest", "java", "io", "alap", "app")
	cppDir := filepath.Join(srcMain, "cpp")
	resDir := filepath.Join(srcMain, "res")
	valuesDir := filepath.Join(resDir, "values")
	drawableDir := filepath.Join(resDir, "drawable")
	assetsDir := filepath.Join(srcMain, "assets")
	wrapperDir := filepath.Join(outputDir, "gradle", "wrapper")

	dirs := []string{
		outputDir,
		appDir,
		srcMain,
		javaPkgDir,
		srcAndroidTest,
		cppDir,
		valuesDir,
		drawableDir,
		assetsDir,
		wrapperDir,
	}

	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", d, err)
		}
	}

	// 1. Root settings.gradle.kts
	settingsGradle := `pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}
dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}
rootProject.name = "` + a.AppName + `"
include(":app")
`

	// 2. Root build.gradle.kts
	// AGP 8.7.3 + Gradle 8.9 support compileSdk 35 and JDK 17.
	rootBuildGradle := `plugins {
    id("com.android.application") version "8.7.3" apply false
    id("org.jetbrains.kotlin.android") version "2.0.21" apply false
}
`

	// 3. gradle.properties (local.properties is deliberately CI-generated)
	gradleProperties := `org.gradle.jvmargs=-Xmx2048m -Dfile.encoding=UTF-8
org.gradle.parallel=true
org.gradle.caching=true
android.useAndroidX=true
android.nonTransitiveRClass=true
`

	// 4. Gradle wrapper metadata only: no binary wrapper jar is committed.
	// Use `gradle wrapper` or gradle/actions/setup-gradle to supply Gradle.
	gradleWrapperProperties := `distributionBase=GRADLE_USER_HOME
distributionPath=wrapper/dists
distributionUrl=https\://services.gradle.org/distributions/gradle-8.9-bin.zip
networkTimeout=10000
validateDistributionUrl=true
zipStoreBase=GRADLE_USER_HOME
zipStorePath=wrapper/dists
`

	// 5. app/build.gradle.kts
	appBuildGradle := fmt.Sprintf(`plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "%s"
    compileSdk = %d
    ndkVersion = "27.0.12077973"

    defaultConfig {
        applicationId = "%s"
        minSdk = %d
        targetSdk = %d
        versionCode = 1
        versionName = "1.0.0"

        // Instrumented smoke test entry point (see app/src/androidTest). The
        // test only proves the scaffold activity launches and renders its
        // explicit fallback UI; it is not a NilLang runtime test.
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"

        ndk {
            abiFilters.addAll(listOf("arm64-v8a", "x86_64"))
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

    externalNativeBuild {
        cmake {
            path = file("src/main/cpp/CMakeLists.txt")
            version = "3.22.1"
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }
}

// Instrumented test dependencies pinned for AGP 8.7.3 / Kotlin 2.0.21 and
// compileSdk 35. They are test-only and do not change the runtime surface of
// the generated app.
dependencies {
    androidTestImplementation("androidx.test:core:1.6.1")
    androidTestImplementation("androidx.test:runner:1.6.2")
    androidTestImplementation("androidx.test:rules:1.6.1")
    androidTestImplementation("androidx.test.ext:junit:1.2.1")
    androidTestImplementation("androidx.test.espresso:espresso-core:3.6.1")
}

// The scaffold uses only Android platform APIs (android.app.Activity and
// org.json) in its main source set, so it needs no AndroidX/Material runtime
// dependencies. The Kotlin Gradle plugin adds kotlin-stdlib automatically.
`, a.PackageID, a.TargetSDK, a.PackageID, a.MinSDK, a.TargetSDK)

	// 6. AndroidManifest.xml
	manifest := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android">

    <uses-permission android:name="android.permission.INTERNET" />
    <uses-permission android:name="android.permission.ACCESS_NETWORK_STATE" />
    <uses-permission android:name="android.permission.VIBRATE" />

    <application
        android:allowBackup="true"
        android:icon="@drawable/ic_launcher"
        android:label="%s"
        android:roundIcon="@drawable/ic_launcher"
        android:supportsRtl="true"
        android:theme="@style/Theme.AlapApp">
        <activity
            android:name=".AlapActivity"
            android:exported="true"
            android:configChanges="orientation|screenSize|screenLayout|keyboardHidden">
            <intent-filter>
                <action android:name="android.intent.action.MAIN" />
                <category android:name="android.intent.category.LAUNCHER" />
            </intent-filter>
        </activity>
    </application>
</manifest>
`, xmlEscape(a.AppName))

	// 7. AlapActivity.kt (Native Activity loader with fallback rendering)
	activityKt := `package io.alap.app

import android.app.Activity
import android.graphics.Color
import android.os.Bundle
import android.util.Log
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import org.json.JSONArray
import org.json.JSONObject

class AlapActivity : Activity() {

    companion object {
        private const val TAG = "AlapActivity"
        private const val ASSET_NAME = "main.nabc"

        // Stable tags consumed by the instrumented smoke test. They identify
        // the scaffold shell and its explicit fallback message; they are not a
        // claim that NilLang bytecode is executed.
        const val TITLE_MARKER = "alap_scaffold_title"
        const val FALLBACK_MARKER = "alap_scaffold_fallback_status"

        // Native accessibility hooks for the scaffold fallback screen. These
        // labels are consumed by AlapAccessibility; they do not imply that the
        // NilLang runtime or a screen-reader bridge is running.
        const val FALLBACK_A11Y_LABEL = "Alap scaffold fallback: native runtime not connected"
        const val FALLBACK_A11Y_STATUS = "Alap scaffold shown. Native runtime not connected."

        init {
            try {
                System.loadLibrary("alap_native")
            } catch (e: UnsatisfiedLinkError) {
                // The scaffold JNI library should be packaged in the APK. If it
                // is missing, the external calls below fail and the activity
                // falls back to an explicit error message instead of crashing.
                Log.e(TAG, "libalap_native.so not loaded", e)
            }
        }
    }

    private external fun alapInit(): Long
    private external fun alapLoadBytecode(handle: Long, bytecode: ByteArray): Boolean
    private external fun alapGetUIJSON(handle: Long): String
    private external fun alapDispatchTouch(handle: Long, x: Float, y: Float): Boolean
    private external fun alapDestroy(handle: Long)

    private var runtimeHandle: Long = 0
    private lateinit var rootContainer: LinearLayout

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val scrollView = ScrollView(this).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT
            )
            setBackgroundColor(Color.parseColor("#F5F5F7"))
        }

        rootContainer = LinearLayout(this).apply {
            layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT
            )
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_HORIZONTAL
            setPadding(32, 64, 32, 64)
        }

        scrollView.addView(rootContainer)
        setContentView(scrollView)

        val titleView = TextView(this).apply {
            text = "Alap Android Scaffold"
            textSize = 22f
            setTextColor(Color.parseColor("#1C1C1E"))
            tag = TITLE_MARKER
        }
        rootContainer.addView(titleView)
        AlapAccessibility.describe(titleView, "Alap Android Scaffold", "Scaffold title")

        loadAndRenderAlapApp()
    }

    override fun onDestroy() {
        if (runtimeHandle != 0L) {
            try {
                alapDestroy(runtimeHandle)
            } catch (e: Throwable) {
                Log.w(TAG, "alapDestroy failed", e)
            }
            runtimeHandle = 0L
        }
        super.onDestroy()
    }

    private fun loadAndRenderAlapApp() {
        try {
            val assetStream = assets.open(ASSET_NAME)
            val bytes = assetStream.readBytes()
            assetStream.close()

            runtimeHandle = try { alapInit() } catch (e: Throwable) { 0L }
            var uiJson = ""
            if (runtimeHandle != 0L) {
                val ok = alapLoadBytecode(runtimeHandle, bytes)
                if (ok) {
                    uiJson = alapGetUIJSON(runtimeHandle)
                }
            }

            if (uiJson.isNotEmpty() && uiJson != "{}") {
                renderUIHierarchy(JSONObject(uiJson), rootContainer)
            } else {
                // Build-only scaffold: the bundled native stub returns an empty
                // UI document. This message is intentional, not a runtime claim.
                val statusText = TextView(this).apply {
                    text = "Alap Android scaffold: " + ASSET_NAME + " loaded (" + bytes.size +
                        " bytes). The bundled native runtime is a build-only stub, so no NilLang UI is rendered."
                    textSize = 16f
                    setTextColor(Color.parseColor("#176BFF"))
                    tag = FALLBACK_MARKER
                }
                rootContainer.addView(statusText)
                AlapAccessibility.describe(statusText, FALLBACK_A11Y_LABEL)
                AlapAccessibility.markLiveRegion(statusText)
                AlapAccessibility.announce(this, FALLBACK_A11Y_STATUS)
            }
        } catch (e: Exception) {
            val errorText = TextView(this).apply {
                text = "Alap Android scaffold error: " + e.message
                textSize = 16f
                setTextColor(Color.RED)
            }
            rootContainer.addView(errorText)
            AlapAccessibility.describe(errorText, "Alap scaffold error", e.message)
            AlapAccessibility.announce(this, "Alap scaffold error: " + e.message)
        }
    }

    private fun renderUIHierarchy(node: JSONObject, parent: ViewGroup) {
        val type = node.optString("type", "Column")
        val props = node.optJSONObject("props") ?: JSONObject()
        val children = node.optJSONArray("children") ?: JSONArray()

        when (type) {
            "Text" -> {
                val tv = TextView(this).apply {
                    text = props.optString("text", "")
                    textSize = props.optDouble("fontSize", 16.0).toFloat()
                    val colorHex = props.optString("color", "#000000")
                    setTextColor(Color.parseColor(colorHex))
                    val layoutParams = LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.WRAP_CONTENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT
                    ).apply {
                        bottomMargin = 16
                    }
                    setLayoutParams(layoutParams)
                }
                parent.addView(tv)
            }
            "Button" -> {
                val btn = Button(this).apply {
                    text = props.optString("text", "Button")
                    val bgHex = props.optString("backgroundColor", "#176BFF")
                    setBackgroundColor(Color.parseColor(bgHex))
                    val fgHex = props.optString("color", "#FFFFFF")
                    setTextColor(Color.parseColor(fgHex))
                    setOnClickListener {
                        if (runtimeHandle != 0L) {
                            alapDispatchTouch(runtimeHandle, it.x, it.y)
                        }
                        Toast.makeText(this@AlapActivity, "Triggered: $text", Toast.LENGTH_SHORT).show()
                    }
                    val layoutParams = LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.WRAP_CONTENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT
                    ).apply {
                        topMargin = 16
                        bottomMargin = 16
                    }
                    setLayoutParams(layoutParams)
                }
                parent.addView(btn)
            }
            "Row" -> {
                val row = LinearLayout(this).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.CENTER
                    layoutParams = LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.MATCH_PARENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT
                    )
                }
                parent.addView(row)
                for (i in 0 until children.length()) {
                    renderUIHierarchy(children.getJSONObject(i), row)
                }
            }
            "Column", "App" -> {
                val col = LinearLayout(this).apply {
                    orientation = LinearLayout.VERTICAL
                    gravity = Gravity.CENTER_HORIZONTAL
                    layoutParams = LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.MATCH_PARENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT
                    )
                }
                parent.addView(col)
                for (i in 0 until children.length()) {
                    renderUIHierarchy(children.getJSONObject(i), col)
                }
            }
        }
    }
}
`

	// 7b. AlapAccessibility.kt — native accessibility hooks for the scaffold.
	// This is a thin wrapper over the Android platform APIs. It is NOT a
	// screen-reader bridge for the Alap/NilLang runtime: the generated app still
	// renders a fallback screen, not a semantic NilLang UI tree.
	accessibilityKt := `package io.alap.app

import android.content.Context
import android.view.View
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityManager

/**
 * Native accessibility hooks for the generated Alap Android scaffold.
 *
 * SCAFFOLD ONLY: this helper lets the fallback screen expose a label and post
 * announcements through the Android platform APIs. It is NOT the Alap runtime
 * accessibility bridge: it does not render the Alap/NilLang semantic tree or
 * translate ui/a11y roles, labels and live regions yet.
 */
object AlapAccessibility {

    /** Mirrors the ui/a11y.LivePoliteness values used by the Alap framework. */
    const val POLITE = "polite"
    const val ASSERTIVE = "assertive"

    @JvmStatic
    fun isEnabled(context: Context): Boolean {
        val manager = context.getSystemService(Context.ACCESSIBILITY_SERVICE) as? AccessibilityManager
        return manager?.isEnabled == true
    }

    /**
     * Posts a screen-reader announcement. Returns false when accessibility is
     * disabled, the text is blank, or the platform rejects the event. It never
     * throws, so callers on the UI thread cannot crash when disabled.
     */
    @JvmStatic
    @Suppress("DEPRECATION")
    fun announce(context: Context, text: String, assertive: Boolean = false): Boolean {
        if (text.isBlank()) {
            return false
        }
        val manager = context.getSystemService(Context.ACCESSIBILITY_SERVICE) as? AccessibilityManager
            ?: return false
        if (!manager.isEnabled) {
            return false
        }

        return try {
            if (assertive) {
                // Interrupt in-progress speech so assertive messages are heard
                // immediately, matching ui/a11y.LiveAssertive semantics.
                manager.interrupt()
            }
            send(manager, context, AccessibilityEvent.TYPE_ANNOUNCEMENT, text)
            true
        } catch (t: Throwable) {
            // Fallback for platforms that reject announcement events.
            try {
                send(manager, context, AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED, text)
                true
            } catch (t2: Throwable) {
                false
            }
        }
    }

    /**
     * Marks a view as an accessibility element with a label and optional hint.
     * This intentionally installs no delegate: it is a thin wrapper over
     * contentDescription + importantForAccessibility.
     */
    @JvmStatic
    fun describe(view: View, label: String, hint: String? = null) {
        view.contentDescription = if (hint.isNullOrBlank()) label else "$label. $hint"
        view.importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_YES
    }

    /**
     * Marks a view as a live region so content updates can be announced.
     * [assertive] mirrors ui/a11y.LiveAssertive.
     */
    @JvmStatic
    fun markLiveRegion(view: View, assertive: Boolean = false) {
        view.accessibilityLiveRegion = if (assertive) {
            View.ACCESSIBILITY_LIVE_REGION_ASSERTIVE
        } else {
            View.ACCESSIBILITY_LIVE_REGION_POLITE
        }
        view.importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_YES
    }

    private fun send(
        manager: AccessibilityManager,
        context: Context,
        eventType: Int,
        text: String
    ) {
        val event = AccessibilityEvent.obtain(eventType)
        event.packageName = context.packageName
        event.className = "android.widget.TextView"
        event.text.add(text)
        manager.sendAccessibilityEvent(event)
    }
}

/**
 * Small convenience wrapper for a view-backed live region.
 */
class AlapLiveRegion(
    private val context: Context,
    private val view: View,
    private val assertive: Boolean = false
) {
    init {
        AlapAccessibility.markLiveRegion(view, assertive)
    }

    fun isEnabled(): Boolean = AlapAccessibility.isEnabled(context)

    fun announce(text: String): Boolean =
        AlapAccessibility.announce(context, text, assertive)
}
`

	// 8. Instrumented smoke test: launches the scaffold activity and asserts the
	// explicit fallback UI. This is deliberately not a NilLang runtime test.
	androidTestKt := `package io.alap.app

import androidx.test.core.app.ActivityScenario
import androidx.test.espresso.Espresso.onView
import androidx.test.espresso.assertion.ViewAssertions.matches
import androidx.test.espresso.matcher.ViewMatchers.isDisplayed
import androidx.test.espresso.matcher.ViewMatchers.withContentDescription
import androidx.test.espresso.matcher.ViewMatchers.withTagValue
import androidx.test.espresso.matcher.ViewMatchers.withText
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.filters.LargeTest
import org.hamcrest.Matchers.containsString
import org.hamcrest.Matchers.equalTo
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Emulator smoke test for the generated scaffold only.
 *
 * It proves that AlapActivity launches and displays the scaffold title and the
 * explicit "build-only stub" fallback message. The bundled native runtime does
 * not execute NABC bytecode or render a NilLang UI, so this test must not be
 * read as a runtime-execution test.
 */
@RunWith(AndroidJUnit4::class)
@LargeTest
class AlapActivityTest {

    @Test
    fun scaffoldFallbackScreenIsDisplayed() {
        ActivityScenario.launch(AlapActivity::class.java).use {
            onView(withTagValue(equalTo(AlapActivity.TITLE_MARKER as Any)))
                .check(matches(isDisplayed()))
            onView(withTagValue(equalTo(AlapActivity.FALLBACK_MARKER as Any)))
                .check(matches(isDisplayed()))
                .check(matches(withContentDescription(AlapActivity.FALLBACK_A11Y_LABEL)))
            onView(withText(containsString("build-only stub")))
                .check(matches(isDisplayed()))
        }
    }
}
`

	// 9. CMakeLists.txt
	cmakeLists := `cmake_minimum_required(VERSION 3.22.1)
project("alap_native" C)

add_library(alap_native SHARED
    alap_jni.c
    alap_runtime_stub.c
)

target_include_directories(alap_native PRIVATE ${CMAKE_CURRENT_SOURCE_DIR})

set_target_properties(alap_native PROPERTIES
    C_STANDARD 11
    C_STANDARD_REQUIRED ON
)

find_library(log-lib log)
find_library(android-lib android)

target_link_libraries(alap_native
    ${log-lib}
    ${android-lib}
)
`

	// 10. alap_jni.c
	jniC := `// JNI bridge for the generated Android scaffold.
//
// Symbol names must stay in sync with:
//   package io.alap.app
//   class AlapActivity
//   private external fun alap*
// i.e. Java_io_alap_app_AlapActivity_<method>.
#include <jni.h>
#include <android/log.h>
#include <stddef.h>
#include <stdint.h>
#include <stdbool.h>
#include <stdlib.h>
#include "nilabi.h"

#define LOG_TAG "Alap_JNI"
#define LOGI(...) __android_log_print(ANDROID_LOG_INFO, LOG_TAG, __VA_ARGS__)
#define LOGE(...) __android_log_print(ANDROID_LOG_ERROR, LOG_TAG, __VA_ARGS__)

JNIEXPORT jlong JNICALL
Java_io_alap_app_AlapActivity_alapInit(JNIEnv *env, jobject thiz) {
    (void)env;
    (void)thiz;
    LOGI("Alap JNI: creating native runtime handle");
    NilContext ctx = alap_runtime_create();
    return (jlong)(intptr_t)ctx;
}

JNIEXPORT jboolean JNICALL
Java_io_alap_app_AlapActivity_alapLoadBytecode(JNIEnv *env, jobject thiz, jlong handle, jbyteArray bytecode) {
    (void)thiz;
    if (handle == 0 || bytecode == NULL) {
        LOGE("Alap JNI: missing runtime handle or bytecode array");
        return JNI_FALSE;
    }

    NilContext ctx = (NilContext)(intptr_t)handle;
    jsize len = (*env)->GetArrayLength(env, bytecode);
    jbyte *bytes = (*env)->GetByteArrayElements(env, bytecode, NULL);
    if (bytes == NULL) {
        LOGE("Alap JNI: unable to access bytecode array");
        return JNI_FALSE;
    }

    NilResult res = alap_runtime_run(ctx, (uint8_t *)bytes, (size_t)len);
    (*env)->ReleaseByteArrayElements(env, bytecode, bytes, JNI_ABORT);

    if (!res.ok) {
        LOGE("Alap JNI: runtime execution error: %s", res.err.message ? res.err.message : "unknown error");
        return JNI_FALSE;
    }
    LOGI("Alap JNI: accepted %d bytes of NABC bytecode", (int)len);
    return JNI_TRUE;
}

JNIEXPORT jstring JNICALL
Java_io_alap_app_AlapActivity_alapGetUIJSON(JNIEnv *env, jobject thiz, jlong handle) {
    (void)thiz;
    if (handle == 0) {
        return (*env)->NewStringUTF(env, "{}");
    }
    NilContext ctx = (NilContext)(intptr_t)handle;
    char *jsonStr = alap_runtime_get_ui_json(ctx);
    if (jsonStr == NULL) {
        return (*env)->NewStringUTF(env, "{}");
    }
    jstring res = (*env)->NewStringUTF(env, jsonStr);
    free(jsonStr);
    return res;
}

JNIEXPORT jboolean JNICALL
Java_io_alap_app_AlapActivity_alapDispatchTouch(JNIEnv *env, jobject thiz, jlong handle, jfloat x, jfloat y) {
    (void)env;
    (void)thiz;
    if (handle == 0) {
        return JNI_FALSE;
    }
    NilContext ctx = (NilContext)(intptr_t)handle;
    return alap_runtime_dispatch_touch(ctx, (float)x, (float)y) ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL
Java_io_alap_app_AlapActivity_alapDestroy(JNIEnv *env, jobject thiz, jlong handle) {
    (void)env;
    (void)thiz;
    if (handle != 0) {
        alap_runtime_destroy((NilContext)(intptr_t)handle);
    }
}
`

	// 11. alap_runtime_stub.c
	// Build-only fallback implementation. This is NOT the NilLang runtime.
	stubC := `// alap_runtime_stub.c — SCAFFOLD ONLY, NOT A NILRUNTIME IMPLEMENTATION.
//
// The generated Android app links against these symbols so that a plain
// ` + "`gradle :app:assembleDebug`" + ` can produce an APK. The stub accepts bytecode,
// reports it as loaded, and returns an empty UI document ("{}"). It does not
// execute NABC instructions, manage state, render widgets, or dispatch events.
//
// Replace this translation unit with the real NilRT/Alap runtime library when
// native Android execution is implemented.
#include <jni.h>
#include <android/log.h>
#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>
#include "nilabi.h"

#define LOG_TAG "AlapRuntimeStub"
#define LOGE(...) __android_log_print(ANDROID_LOG_ERROR, LOG_TAG, __VA_ARGS__)
#define LOGW(...) __android_log_print(ANDROID_LOG_WARN, LOG_TAG, __VA_ARGS__)
#define LOGI(...) __android_log_print(ANDROID_LOG_INFO, LOG_TAG, __VA_ARGS__)

#define ALAP_SCAFFOLD_MAGIC 0x414C4150u /* "ALAP" */

typedef struct AlapScaffoldContext {
    uint32_t magic;
    size_t   bytecode_len;
    bool     bytecode_loaded;
} AlapScaffoldContext;

static AlapScaffoldContext *scaffold_context(NilContext opaque) {
    AlapScaffoldContext *ctx = (AlapScaffoldContext *)opaque;
    if (ctx == NULL || ctx->magic != ALAP_SCAFFOLD_MAGIC) {
        return NULL;
    }
    return ctx;
}

NilContext alap_runtime_create(void) {
    AlapScaffoldContext *ctx = (AlapScaffoldContext *)calloc(1, sizeof(*ctx));
    if (ctx == NULL) {
        LOGE("unable to allocate scaffold runtime context");
        return NULL;
    }
    ctx->magic = ALAP_SCAFFOLD_MAGIC;
    LOGW("created build-only scaffold runtime context (no NilLang execution)");
    return (NilContext)ctx;
}

void alap_runtime_destroy(NilContext opaque) {
    AlapScaffoldContext *ctx = scaffold_context(opaque);
    if (ctx == NULL) {
        return;
    }
    ctx->magic = 0;
    free(ctx);
    LOGI("destroyed scaffold runtime context");
}

NilResult alap_runtime_run(NilContext opaque, uint8_t *nabc, size_t nabc_len) {
    NilResult result;
    memset(&result, 0, sizeof(result));

    AlapScaffoldContext *ctx = scaffold_context(opaque);
    if (ctx == NULL) {
        result.ok = false;
        result.err.code = 1;
        result.err.message = "invalid scaffold runtime context";
        return result;
    }
    if (nabc == NULL && nabc_len > 0) {
        result.ok = false;
        result.err.code = 2;
        result.err.message = "null bytecode buffer";
        return result;
    }

    ctx->bytecode_len = nabc_len;
    ctx->bytecode_loaded = true;
    result.ok = true;
    LOGW("accepted %zu NABC bytes; scaffold stub does not execute bytecode", nabc_len);
    return result;
}

bool alap_runtime_dispatch_touch(NilContext opaque, float x, float y) {
    (void)x;
    (void)y;
    if (scaffold_context(opaque) == NULL) {
        return false;
    }
    LOGW("touch dispatch ignored by build-only scaffold stub");
    return false;
}

char *alap_runtime_get_ui_json(NilContext opaque) {
    if (scaffold_context(opaque) == NULL) {
        return NULL;
    }
    char *json = (char *)malloc(3);
    if (json == NULL) {
        return NULL;
    }
    memcpy(json, "{}", 3);
    return json;
}
`

	// 12. nilabi.h header inside cpp directory
	nilabiH := `#pragma once
#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>

#ifdef __cplusplus
extern "C" {
#endif

// C ABI expected by the generated JNI bridge. In a scaffold build these
// symbols are supplied by alap_runtime_stub.c; a real NilRT port must provide
// the same contract without the stub translation unit.
typedef void* NilContext;

typedef struct NilError {
    int32_t     code;
    const char* message;
} NilError;

typedef struct NilValue {
    int32_t kind;
} NilValue;

typedef struct NilResult {
    bool        ok;
    NilValue    value;
    NilError    err;
} NilResult;

NilContext alap_runtime_create(void);
void       alap_runtime_destroy(NilContext ctx);
NilResult  alap_runtime_run(NilContext ctx, uint8_t* nabc, size_t nabc_len);
bool       alap_runtime_dispatch_touch(NilContext ctx, float x, float y);
char*      alap_runtime_get_ui_json(NilContext ctx);

#ifdef __cplusplus
}
#endif
`

	// 13. res/values/styles.xml & strings.xml
	stringsXml := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="app_name">%s</string>
</resources>
`, xmlEscape(a.AppName))

	stylesXml := `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <style name="Theme.AlapApp" parent="android:Theme.Material.Light.NoActionBar">
        <item name="android:statusBarColor">#176BFF</item>
    </style>
</resources>
`

	iconXml := `<?xml version="1.0" encoding="utf-8"?>
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="48dp"
    android:height="48dp"
    android:viewportWidth="48"
    android:viewportHeight="48">
    <path
        android:fillColor="#176BFF"
        android:pathData="M0,0h48v48h-48z" />
    <path
        android:fillColor="#FFFFFF"
        android:pathData="M12,12h24v24h-24z" />
</vector>
`

	proguardRules := `# Generated scaffold: release shrinking is disabled.
# Add keep rules here when the real NilRT native/runtime libraries are linked.
`

	gitignore := `# Generated by alap build android
.gradle/
build/
local.properties
.idea/
*.iml
.DS_Store
`

	// Write all files
	fileMap := map[string]string{
		filepath.Join(outputDir, "settings.gradle.kts"):        settingsGradle,
		filepath.Join(outputDir, "build.gradle.kts"):           rootBuildGradle,
		filepath.Join(outputDir, "gradle.properties"):          gradleProperties,
		filepath.Join(wrapperDir, "gradle-wrapper.properties"): gradleWrapperProperties,
		filepath.Join(outputDir, ".gitignore"):                 gitignore,
		filepath.Join(appDir, "build.gradle.kts"):              appBuildGradle,
		filepath.Join(appDir, "proguard-rules.pro"):            proguardRules,
		filepath.Join(srcMain, "AndroidManifest.xml"):          manifest,
		filepath.Join(javaPkgDir, "AlapActivity.kt"):           activityKt,
		filepath.Join(javaPkgDir, "AlapAccessibility.kt"):      accessibilityKt,
		filepath.Join(srcAndroidTest, "AlapActivityTest.kt"):   androidTestKt,
		filepath.Join(cppDir, "CMakeLists.txt"):                cmakeLists,
		filepath.Join(cppDir, "alap_jni.c"):                    jniC,
		filepath.Join(cppDir, "alap_runtime_stub.c"):           stubC,
		filepath.Join(cppDir, "nilabi.h"):                      nilabiH,
		filepath.Join(valuesDir, "strings.xml"):                stringsXml,
		filepath.Join(valuesDir, "styles.xml"):                 stylesXml,
		filepath.Join(drawableDir, "ic_launcher.xml"):          iconXml,
	}

	for path, content := range fileMap {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			return fmt.Errorf("failed writing %s: %w", path, err)
		}
	}

	// Always write the asset: an empty input still produces a valid scaffold
	// that the activity can open, and ValidateProject can check the asset.
	if len(bytecode) == 0 {
		bytecode = []byte("NABC")
	}
	assetPath := filepath.Join(assetsDir, "main.nabc")
	if err := os.WriteFile(assetPath, bytecode, 0644); err != nil {
		return fmt.Errorf("failed writing asset %s: %w", assetPath, err)
	}

	return nil
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	if err := xml.EscapeText(&buf, []byte(s)); err != nil {
		return s
	}
	return buf.String()
}

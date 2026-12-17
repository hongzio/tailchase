plugins {
    id("com.android.application") version "9.5.3"
}

// Release signing reads the keystore from the environment so no secret is
// stored in the repository. Without it, assembleRelease builds an unsigned APK.
val releaseKeystore = providers.environmentVariable("TAILCHASE_RELEASE_KEYSTORE")
val releasePassword = providers.environmentVariable("TAILCHASE_RELEASE_STORE_PASSWORD")

android {
    namespace = "io.github.hongzio.tailchase"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.hongzio.tailchase"
        minSdk = 26
        targetSdk = 36
        versionCode = 4
        versionName = "0.2.0"
    }

    signingConfigs {
        create("release") {
            if (releaseKeystore.isPresent) {
                storeFile = file(releaseKeystore.get())
                storePassword = releasePassword.get()
                keyAlias = providers.environmentVariable("TAILCHASE_RELEASE_KEY_ALIAS").getOrElse("tailchase-upload")
                // PKCS12 keystores use the store password for the key.
                keyPassword = storePassword
            }
        }
    }

    buildTypes {
        release {
            if (releaseKeystore.isPresent) signingConfig = signingConfigs.getByName("release")
        }
    }
}

androidComponents {
    onVariants(selector().withBuildType("debug")) { variant ->
        // Keep existing development installs and their app data upgradeable.
        variant.applicationId.set("io.github.hongzio.tailchase.debug")
    }
}

val goModule = rootProject.layout.projectDirectory.dir("../mobile")
val desktopModule = rootProject.layout.projectDirectory.dir("..")
val goTools = layout.buildDirectory.dir("gomobile/bin")
val tailcatAar = layout.buildDirectory.file("gomobile/tailcat.aar")
val sdkDirectory = androidComponents.sdkComponents.sdkDirectory
val executableSuffix = if (System.getProperty("os.name").startsWith("Windows")) ".exe" else ""

val installGoMobile = tasks.register<Exec>("installGoMobile") {
    workingDir(goModule)
    inputs.files(goModule.file("go.mod"), goModule.file("go.sum"), desktopModule.file("go.mod"), desktopModule.file("go.sum"))
    outputs.files(goTools.map { listOf(it.file("gomobile$executableSuffix"), it.file("gobind$executableSuffix")) })
    val tools = goTools.get().asFile
    environment("GOBIN", tools.absolutePath)
    commandLine("go", "install", "golang.org/x/mobile/cmd/gomobile", "golang.org/x/mobile/cmd/gobind")
}

val bindTailcat = tasks.register<Exec>("bindTailcat") {
    workingDir(goModule)
    inputs.files(installGoMobile, fileTree(goModule) {
        include("*.go", "go.mod", "go.sum")
        exclude("*_test.go")
    }, fileTree(desktopModule.dir("internal/app")) {
        include("*.go")
        exclude("*_test.go")
    })
    outputs.file(tailcatAar)
    val tools = goTools.get().asFile
    environment("PATH", tools.absolutePath + File.pathSeparator + System.getenv("PATH"))
    doFirst {
        val sdk = sdkDirectory.get().asFile
        environment("ANDROID_HOME", sdk.absolutePath)
        environment("ANDROID_NDK_HOME", sdk.resolve("ndk/28.2.13676358").absolutePath)
    }
    commandLine(
        tools.resolve("gomobile$executableSuffix").absolutePath,
        "bind", "-target=android/arm64,android/amd64", "-androidapi=26",
        "-ldflags=-s -w", "-o", tailcatAar.get().asFile.absolutePath, ".",
    )
}

dependencies {
    implementation(files(tailcatAar).builtBy(bindTailcat))
    // Google's code scanner UI needs no camera permission.
    implementation("com.google.android.gms:play-services-code-scanner:16.1.0")
}

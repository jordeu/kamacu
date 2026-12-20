plugins {
    id("com.android.application")
}

android {
    namespace = "net.jordeu.kamacu.companion"
    compileSdk = 36

    defaultConfig {
        applicationId = "net.jordeu.kamacu.companion"
        minSdk = 31
        targetSdk = 36
        versionCode = providers.gradleProperty("kamacuVersionCode").orNull?.toInt() ?: 2
        versionName = providers.gradleProperty("kamacuVersion").getOrElse("1.1")
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildTypes {
        debug {
            applicationIdSuffix = ".debug"
        }
        // The release workflow signs the APK outside Gradle.
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
        }
        // Private sideload. Keep the same local signing key for upgrades.
        create("household") {
            initWith(getByName("release"))
            signingConfig = signingConfigs.getByName("debug")
        }
    }

    buildFeatures {
        viewBinding = true
    }
}

dependencies {
    val okhttp = "5.4.0" // 5.5 requires compileSdk 37.
    implementation("androidx.activity:activity:1.13.1")
    implementation("androidx.lifecycle:lifecycle-viewmodel:2.10.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation("com.squareup.okhttp3:okhttp:$okhttp")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20261213")
    testImplementation("com.squareup.okhttp3:mockwebserver:$okhttp")
    testImplementation("com.squareup.okhttp3:okhttp-tls:$okhttp")
    androidTestImplementation("androidx.test:runner:1.7.0")
    androidTestImplementation("androidx.test.ext:junit:1.3.0")
    androidTestImplementation("com.squareup.okhttp3:mockwebserver:$okhttp")
}

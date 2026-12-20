plugins {
    id("com.android.application")
}

android {
    namespace = "net.jordeu.kamacutv"
    compileSdk = 36
    defaultConfig {
        applicationId = "net.jordeu.kamacutv"
        minSdk = 28
        targetSdk = 36
        versionCode = 6
        versionName = "2.1"
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    buildTypes {
        debug {
            applicationIdSuffix = ".testtv"
            resValue("string", "app_name", "Kamacu TV Test")
        }
        create("household") {
            initWith(getByName("release"))
            // As in GuimTV, private sideloads keep this machine's signer.
            signingConfig = signingConfigs.getByName("debug")
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"))
        }
    }
    buildFeatures {
        resValues = true
    }
}

dependencies {
    implementation("androidx.activity:activity:1.11.0")
    testImplementation("junit:junit:4.13.2")
    androidTestImplementation("androidx.test:runner:1.6.2")
    androidTestImplementation("androidx.test.ext:junit:1.2.1")
}

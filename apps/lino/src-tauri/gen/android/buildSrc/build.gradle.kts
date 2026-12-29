plugins {
    `kotlin-dsl`
}

gradlePlugin {
    plugins {
        create("pluginsForCoolKids") {
            id = "rust"
            implementationClass = "RustPlugin"
        }
    }
}

repositories {
    google()
    mavenCentral()
}

dependencies {
    compileOnly(gradleApi())
    testImplementation("junit:junit:4.13.2")
    implementation("com.android.tools.build:gradle:9.5.2")
    // The Android Gradle plugin brings an older Kotlin Gradle plugin, and the
    // classes of buildSrc take precedence over the build script classpath of
    // the root project. Declare the version of the root project here too.
    // Remove this when the Android Gradle plugin brings this version or newer.
    implementation("org.jetbrains.kotlin:kotlin-gradle-plugin:2.4.20")
}

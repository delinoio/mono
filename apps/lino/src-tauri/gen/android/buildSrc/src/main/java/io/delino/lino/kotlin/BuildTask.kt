import java.io.File
import org.apache.tools.ant.taskdefs.condition.Os
import org.gradle.api.DefaultTask
import org.gradle.api.GradleException
import org.gradle.api.logging.LogLevel
import org.gradle.api.tasks.Input
import org.gradle.api.tasks.TaskAction
import javax.inject.Inject
import org.gradle.process.ExecOperations
import org.gradle.process.ExecResult
import org.gradle.process.ProcessExecutionException

abstract class BuildTask : DefaultTask() {
    @get:Inject
    abstract val execOperations: ExecOperations

    @Input
    var rootDirRel: String? = null
    @Input
    var projectDir: String? = null
    @Input
    var target: String? = null
    @Input
    var release: Boolean? = null

    @TaskAction
    fun assemble() {
        val executable = """pnpm""";
        val candidates = if (Os.isFamily(Os.FAMILY_WINDOWS)) {
            listOf(executable, "$executable.exe", "$executable.cmd", "$executable.bat")
        } else {
            listOf(executable)
        }
        runWithExecutableFallback(candidates, Os.isFamily(Os.FAMILY_WINDOWS), ::runTauriCli)
    }

    fun runTauriCli(executable: String): ExecResult {
        val rootDirRel = rootDirRel ?: throw GradleException("rootDirRel cannot be null")
        val target = target ?: throw GradleException("target cannot be null")
        val release = release ?: throw GradleException("release cannot be null")
        val args = listOf("tauri", "android", "android-studio-script");

        return execOperations.exec {
            workingDir(File(projectDir, rootDirRel))
            executable(executable)
            args(args)
            if (logger.isEnabled(LogLevel.DEBUG)) {
                args("-vv")
            } else if (logger.isEnabled(LogLevel.INFO)) {
                args("-v")
            }
            if (release) {
                args("--release")
            }
            args(listOf("--target", target))
            // Keep non-zero exits out of the startup fallback; they are reported below.
            isIgnoreExitValue = true
        }
    }
}

internal fun runWithExecutableFallback(
    candidates: List<String>,
    isWindows: Boolean,
    run: (String) -> ExecResult,
) {
    var lastStartFailure: ProcessExecutionException? = null
    for (candidate in candidates) {
        val result = try {
            run(candidate)
        } catch (failure: ProcessExecutionException) {
            if (!isWindows) throw failure
            lastStartFailure = failure
            continue
        }
        result.assertNormalExitValue()
        return
    }
    lastStartFailure?.let { throw it }
}

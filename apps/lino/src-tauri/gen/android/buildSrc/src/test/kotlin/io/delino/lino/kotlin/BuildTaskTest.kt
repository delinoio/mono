import org.gradle.process.ExecResult
import org.gradle.process.ProcessExecutionException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Assert.fail
import org.junit.Test

class BuildTaskTest {
    @Test
    fun `tries the next executable after a start failure`() {
        val attempted = mutableListOf<String>()

        runWithExecutableFallback(listOf("pnpm", "pnpm.cmd"), true) { executable ->
            attempted += executable
            if (executable == "pnpm") throw ProcessExecutionException("could not start pnpm")
            result(0)
        }

        assertEquals(listOf("pnpm", "pnpm.cmd"), attempted)
    }

    @Test
    fun `does not retry after a started executable exits unsuccessfully`() {
        val attempted = mutableListOf<String>()

        try {
            runWithExecutableFallback(listOf("pnpm", "pnpm.cmd"), true) { executable ->
                attempted += executable
                result(1)
            }
            fail("Expected the Tauri CLI exit to fail the build")
        } catch (failure: ProcessExecutionException) {
            assertEquals("Tauri CLI exited with 1", failure.message)
        }

        assertEquals(listOf("pnpm"), attempted)
    }

    @Test
    fun `reports the last start failure when no Windows executable starts`() {
        val attempted = mutableListOf<String>()
        val lastFailure = ProcessExecutionException("could not start pnpm.cmd")

        try {
            runWithExecutableFallback(listOf("pnpm", "pnpm.cmd"), true) { executable ->
                attempted += executable
                throw if (executable == "pnpm") {
                    ProcessExecutionException("could not start pnpm")
                } else {
                    lastFailure
                }
            }
            fail("Expected the last start failure to be reported")
        } catch (failure: ProcessExecutionException) {
            assertSame(lastFailure, failure)
        }

        assertEquals(listOf("pnpm", "pnpm.cmd"), attempted)
    }

    @Test
    fun `does not retry start failures outside Windows`() {
        val firstFailure = ProcessExecutionException("could not start pnpm")
        val attempted = mutableListOf<String>()

        try {
            runWithExecutableFallback(listOf("pnpm", "pnpm.cmd"), false) { executable ->
                attempted += executable
                throw firstFailure
            }
            fail("Expected the start failure to be reported")
        } catch (failure: ProcessExecutionException) {
            assertSame(firstFailure, failure)
        }

        assertEquals(listOf("pnpm"), attempted)
    }

    private fun result(exitCode: Int): ExecResult = object : ExecResult {
        override fun getExitValue(): Int = exitCode

        override fun assertNormalExitValue(): ExecResult {
            if (exitCode != 0) throw ProcessExecutionException("Tauri CLI exited with $exitCode")
            return this
        }

        override fun rethrowFailure(): ExecResult = this
    }
}

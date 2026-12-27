package sh.kavi.fasttravel.localsearch.settings

import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import java.io.File

/**
 * Google Play does not accept MANAGE_EXTERNAL_STORAGE for file search, and the
 * release workflow uploads the "play" flavor there automatically. These checks
 * keep the permission where it belongs: only in the "full" flavor's manifest.
 */
class PlayManifestTest {
    private fun source(path: String): File =
        listOf(File(path), File("app/$path")).first { it.exists() }

    @Test
    fun `the shared manifest never declares all-files access`() {
        assertFalse(
            source("src/main/AndroidManifest.xml").readText().contains("MANAGE_EXTERNAL_STORAGE"),
            "MANAGE_EXTERNAL_STORAGE in src/main would ship to Google Play",
        )
    }

    @Test
    fun `there is no play-specific manifest adding it back`() {
        val play = listOf(File("src/play/AndroidManifest.xml"), File("app/src/play/AndroidManifest.xml")).firstOrNull { it.exists() }
        assertFalse(play?.readText()?.contains("MANAGE_EXTERNAL_STORAGE") ?: false)
    }

    @Test
    fun `the full flavor declares it`() {
        assertTrue(source("src/full/AndroidManifest.xml").readText().contains("MANAGE_EXTERNAL_STORAGE"))
    }
}

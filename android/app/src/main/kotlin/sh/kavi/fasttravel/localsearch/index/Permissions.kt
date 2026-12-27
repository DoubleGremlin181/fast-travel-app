package sh.kavi.fasttravel.localsearch.index

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.Settings
import androidx.core.content.ContextCompat
import sh.kavi.fasttravel.BuildConfig

// Permission string constants declared as literals so [requiredPermissions] has
// no android.* dependency at runtime (pure, JVM-testable).

private const val PERM_MEDIA_IMAGES = "android.permission.READ_MEDIA_IMAGES"
private const val PERM_MEDIA_VIDEO  = "android.permission.READ_MEDIA_VIDEO"
private const val PERM_MEDIA_AUDIO  = "android.permission.READ_MEDIA_AUDIO"
private const val PERM_STORAGE      = "android.permission.READ_EXTERNAL_STORAGE"

/**
 * How much of shared storage local search can see.
 *
 *  - [ALL_FILES]: every file and folder in shared storage.
 *  - [MEDIA_ONLY]: photos, videos and audio — what the media permissions expose
 *    on Android 11 and later.
 *  - [NONE]: nothing granted.
 */
enum class StorageAccess { NONE, MEDIA_ONLY, ALL_FILES }

/**
 * Whether "All files access" is a separate grant the app can ask for: it
 * exists from Android 11 ([sdkInt] 30), and only builds that declare the
 * permission ([declared] — the "full" flavor, not the Google Play one) can
 * be given it.
 *
 * Pure — JVM-testable.
 */
fun hasAllFilesSetting(sdkInt: Int, declared: Boolean): Boolean = declared && sdkInt >= 30

/**
 * Combines the grants into a [StorageAccess] level.
 *
 * [runtimeGranted] is the media/storage runtime permission; [allFilesGranted]
 * is the Android 11+ "All files access" setting. Before Android 11 the storage
 * permission alone covers every file, in every build.
 *
 * Pure — JVM-testable.
 */
fun storageAccess(sdkInt: Int, runtimeGranted: Boolean, allFilesGranted: Boolean): StorageAccess = when {
    sdkInt >= 30 && allFilesGranted -> StorageAccess.ALL_FILES
    sdkInt < 30 && runtimeGranted -> StorageAccess.ALL_FILES
    runtimeGranted -> StorageAccess.MEDIA_ONLY
    else -> StorageAccess.NONE
}

/** Whether this build can be granted "All files access" on this device. */
fun canRequestAllFiles(): Boolean =
    hasAllFilesSetting(Build.VERSION.SDK_INT, BuildConfig.ALL_FILES_ACCESS)

/**
 * Returns the runtime permissions for local search at the given [sdkInt].
 *
 * API 33+ (Android 13): scoped media permissions (READ_MEDIA_IMAGES / VIDEO / AUDIO).
 * API ≤ 32:            READ_EXTERNAL_STORAGE (with maxSdkVersion="32" in the manifest).
 *
 * On Android 11+ these only reveal media; "All files access" (see
 * [allFilesAccessIntent]) is what reveals everything else.
 *
 * Pure — no android.* runtime calls; testable on the JVM.
 */
fun requiredPermissions(sdkInt: Int): List<String> =
    if (sdkInt >= 33) {
        listOf(PERM_MEDIA_IMAGES, PERM_MEDIA_VIDEO, PERM_MEDIA_AUDIO)
    } else {
        listOf(PERM_STORAGE)
    }

/** The current [StorageAccess] level on this device. */
fun currentStorageAccess(context: Context): StorageAccess {
    val runtime = requiredPermissions(Build.VERSION.SDK_INT).all { perm ->
        ContextCompat.checkSelfPermission(context, perm) == PackageManager.PERMISSION_GRANTED
    }
    val allFiles = canRequestAllFiles() && Build.VERSION.SDK_INT >= Build.VERSION_CODES.R &&
        Environment.isExternalStorageManager()
    return storageAccess(Build.VERSION.SDK_INT, runtime, allFiles)
}

/**
 * Returns true when local search can see at least media on this device.
 */
fun hasLocalSearchPermission(context: Context): Boolean =
    currentStorageAccess(context) != StorageAccess.NONE

/**
 * The system screen where the user turns on "All files access" for this app
 * (Android 11+). Falls back to the list of all apps when the per-app screen
 * is not available on the device.
 */
fun allFilesAccessIntent(context: Context): Intent {
    val perApp = Intent(
        Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION,
        Uri.fromParts("package", context.packageName, null),
    )
    return if (perApp.resolveActivity(context.packageManager) != null) {
        perApp
    } else {
        Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION)
    }
}

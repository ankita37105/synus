package com.nexus.share

import android.content.ContentResolver
import android.net.Uri
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap

/**
 * Resolves shared image [Uri]s to in-memory [ShareAttachment]s via the [ContentResolver].
 *
 * Reading the bytes is blocking I/O, so this must run off the main thread (the activity calls it
 * from the API's IO dispatcher). Images larger than [MAX_BYTES] are skipped rather than loaded, so a
 * stray huge file can never OOM the lightweight share path; everything else is read fully so the
 * upload does not hold the content provider open during a slow network post.
 */
internal object Attachments {

    /** Upper bound on a single shared image. Keeps memory bounded on low-RAM devices. */
    const val MAX_BYTES: Long = 8L * 1024 * 1024

    fun resolve(resolver: ContentResolver, uris: List<Uri>): List<ShareAttachment> =
        uris.mapNotNull { uri -> resolveOne(resolver, uri) }

    private fun resolveOne(resolver: ContentResolver, uri: Uri): ShareAttachment? {
        val declaredSize = querySize(resolver, uri)
        if (declaredSize != null && declaredSize > MAX_BYTES) return null

        val bytes = runCatching {
            resolver.openInputStream(uri)?.use { input ->
                input.readBoundedBytes(MAX_BYTES)
            }
        }.getOrNull() ?: return null

        val mime = resolver.getType(uri) ?: guessMime(uri) ?: "application/octet-stream"
        val name = queryDisplayName(resolver, uri) ?: fallbackName(uri, mime)
        return ShareAttachment(bytes = bytes, mimeType = mime, fileName = name)
    }

    /** Read up to [limit] bytes; return null if the stream exceeds it (oversized, skip the image). */
    private fun java.io.InputStream.readBoundedBytes(limit: Long): ByteArray? {
        val buffer = java.io.ByteArrayOutputStream()
        val chunk = ByteArray(16 * 1024)
        var total = 0L
        while (true) {
            val read = read(chunk)
            if (read == -1) break
            total += read
            if (total > limit) return null
            buffer.write(chunk, 0, read)
        }
        return buffer.toByteArray()
    }

    private fun querySize(resolver: ContentResolver, uri: Uri): Long? =
        queryColumn(resolver, uri, OpenableColumns.SIZE)?.toLongOrNull()

    private fun queryDisplayName(resolver: ContentResolver, uri: Uri): String? =
        queryColumn(resolver, uri, OpenableColumns.DISPLAY_NAME)?.takeIf { it.isNotBlank() }

    private fun queryColumn(resolver: ContentResolver, uri: Uri, column: String): String? {
        if (uri.scheme != ContentResolver.SCHEME_CONTENT) return null
        return runCatching {
            resolver.query(uri, arrayOf(column), null, null, null)?.use { cursor ->
                if (cursor.moveToFirst()) {
                    val idx = cursor.getColumnIndex(column)
                    if (idx >= 0 && !cursor.isNull(idx)) cursor.getString(idx) else null
                } else {
                    null
                }
            }
        }.getOrNull()
    }

    private fun guessMime(uri: Uri): String? {
        val ext = MimeTypeMap.getFileExtensionFromUrl(uri.toString()).takeIf { it.isNotBlank() }
            ?: return null
        return MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext.lowercase())
    }

    private fun fallbackName(uri: Uri, mime: String): String {
        val ext = MimeTypeMap.getSingleton().getExtensionFromMimeType(mime) ?: "img"
        val stem = uri.lastPathSegment?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
            ?: "shared-${System.currentTimeMillis()}"
        return if (stem.contains('.')) stem else "$stem.$ext"
    }
}

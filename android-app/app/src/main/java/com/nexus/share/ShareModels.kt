package com.nexus.share

import android.content.Intent
import android.net.Uri
import android.os.Build

/**
 * Immutable value types that flow through the share pipeline.
 *
 * [SharedContent] is the cheap, resolver-free view of an incoming `ACTION_SEND` /
 * `ACTION_SEND_MULTIPLE` intent (text plus image [Uri]s). The bytes behind those Uris are only read
 * later, off the main thread, producing [ShareAttachment]s that — together with the text — make up a
 * [ShareSubmission] handed to the [ShareApi]. Keeping the Android intent parsing separate from the
 * network payload keeps the API seam testable with plain data.
 */
internal data class SharedContent(
    val text: String?,
    val subject: String?,
    val imageUris: List<Uri>,
) {
    val isEmpty: Boolean
        get() = text.isNullOrBlank() && imageUris.isEmpty()

    companion object {
        /**
         * Pull shareable content out of an incoming intent. Handles `ACTION_SEND` (single text or
         * image) and `ACTION_SEND_MULTIPLE` (several images). Unknown actions yield empty content.
         */
        fun fromIntent(intent: Intent?): SharedContent {
            if (intent == null) return SharedContent(null, null, emptyList())

            val subject = intent.getStringExtra(Intent.EXTRA_SUBJECT)?.takeIf { it.isNotBlank() }
            val text = intent.getStringExtra(Intent.EXTRA_TEXT)?.takeIf { it.isNotBlank() }

            val uris: List<Uri> = when (intent.action) {
                Intent.ACTION_SEND -> listOfNotNull(intent.streamUri())
                Intent.ACTION_SEND_MULTIPLE -> intent.streamUris()
                else -> emptyList()
            }.filter { it.isImageLike() }

            return SharedContent(text = text, subject = subject, imageUris = uris)
        }

        @Suppress("DEPRECATION")
        private fun Intent.streamUri(): Uri? =
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
            } else {
                getParcelableExtra(Intent.EXTRA_STREAM)
            }

        @Suppress("DEPRECATION")
        private fun Intent.streamUris(): List<Uri> =
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
            } else {
                getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM).orEmpty()
            }

        /** Accept only content/file Uris; drop anything that is clearly a remote web resource. */
        private fun Uri.isImageLike(): Boolean =
            scheme == "content" || scheme == "file"
    }
}

/** A single image resolved to bytes, ready to upload. */
internal data class ShareAttachment(
    val bytes: ByteArray,
    val mimeType: String,
    val fileName: String,
) {
    // Data class equals/hashCode on a ByteArray compares references; override for value semantics so
    // deduping / testing behaves intuitively.
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is ShareAttachment) return false
        return bytes.contentEquals(other.bytes) &&
            mimeType == other.mimeType &&
            fileName == other.fileName
    }

    override fun hashCode(): Int {
        var result = bytes.contentHashCode()
        result = 31 * result + mimeType.hashCode()
        result = 31 * result + fileName.hashCode()
        return result
    }
}

/** Fully-resolved payload posted to a 24/7 agent thread. */
internal data class ShareSubmission(
    val text: String?,
    val subject: String?,
    val attachments: List<ShareAttachment>,
    val sourcePackage: String?,
)

/** Outcome of a share post. [Failure.reason] is a short, user-facing string. */
internal sealed interface ShareResult {
    data class Success(val messageId: String?) : ShareResult
    data class Failure(val reason: String) : ShareResult
}

package com.nexus.share

import android.content.ContentResolver
import android.os.Bundle
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * The system "Share to Nexus" target. Registered for `ACTION_SEND` / `ACTION_SEND_MULTIPLE` (text,
 * URLs and images), it appends whatever the user shared to their always-on 24/7 agent thread and
 * gets out of the way.
 *
 * It is intentionally chromeless: no layout is set, so with a translucent theme the share sheet
 * simply dismisses and the result is reported with a [Toast]. All real work (resolving image bytes,
 * the HTTP post) happens off the main thread via [ShareApi]; the activity only orchestrates and then
 * finishes. It never reads anything beyond the single intent that launched it.
 *
 * Revenue model note: posts authenticate with the user's own stored token (BYOK / metered wholesale
 * key). There is no proxying or rotation here — just the user's key talking to their backend.
 */
class ShareTargetActivity : ComponentActivity() {

    private val api: ShareApi = HttpShareApi()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val content = SharedContent.fromIntent(intent)
        if (content.isEmpty) {
            finishWith("Nothing to share")
            return
        }

        val config = ShareConfig.from(this)
        if (config == null) {
            finishWith("Open Nexus and sign in first")
            return
        }

        // referrer is the surest signal of the sharing app; callingPackage is usually null for
        // ACTION_SEND since the share sheet launches us, so fall back to it only if present.
        val sourcePackage = callingPackage ?: referrer?.host

        lifecycleScope.launch {
            val submission = withContext(Dispatchers.IO) {
                buildSubmission(contentResolver, content, sourcePackage)
            }
            val result = api.post(config, submission)
            finishWith(result.toUserMessage(droppedImages = content.imageUris.size - submission.attachments.size))
        }
    }

    private fun buildSubmission(
        resolver: ContentResolver,
        content: SharedContent,
        sourcePackage: String?,
    ): ShareSubmission {
        val attachments = Attachments.resolve(resolver, content.imageUris)
        return ShareSubmission(
            text = content.text,
            subject = content.subject,
            attachments = attachments,
            sourcePackage = sourcePackage,
        )
    }

    private fun ShareResult.toUserMessage(droppedImages: Int): String = when (this) {
        is ShareResult.Success ->
            if (droppedImages > 0) {
                "Shared to Nexus ($droppedImages image(s) skipped — too large)"
            } else {
                "Shared to Nexus"
            }
        is ShareResult.Failure -> reason
    }

    private fun finishWith(message: String) {
        Toast.makeText(applicationContext, message, Toast.LENGTH_SHORT).show()
        finish()
    }
}

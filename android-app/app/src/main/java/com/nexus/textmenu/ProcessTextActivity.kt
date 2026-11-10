package com.nexus.textmenu

import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.os.Build
import android.os.Bundle
import android.view.Gravity
import android.view.WindowManager
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent

/**
 * Entry point for the Android text-selection menu ("PROCESS_TEXT").
 *
 * When the user selects text in any app and taps "Nexus" in the floating toolbar, the system launches
 * this activity with [Intent.ACTION_PROCESS_TEXT]. We render a translucent, dark-first bottom sheet
 * ([ProcessTextSheet]) that streams an answer from the backend `POST /v1/chat/completions`.
 *
 * If the selection is editable (the host did not set [Intent.EXTRA_PROCESS_TEXT_READONLY]) we offer
 * "Replace", which returns the generated text to the host via [Intent.EXTRA_PROCESS_TEXT] so it
 * overwrites the selection. Read-only selections still get "Copy". The activity is a thin transparent
 * shell: no window chrome, finishes on scrim tap, and never persists anything itself.
 *
 * Register in the manifest (owned by the app role) with an intent filter for
 * `android.intent.action.PROCESS_TEXT` + `mimeType="text/plain"`, and a translucent/no-title theme.
 */
class ProcessTextActivity : ComponentActivity() {

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val selected = readSelection(intent)
        val readOnly = intent.getBooleanExtra(Intent.EXTRA_PROCESS_TEXT_READONLY, false)

        if (selected.isBlank()) {
            // Nothing actionable was handed to us; leave the host untouched.
            finish()
            return
        }

        configureTranslucentWindow()

        setContent {
            ProcessTextSheet(
                selectedText = selected,
                readOnly = readOnly,
                onReplace = ::finishWithReplacement,
                onCopy = ::copyToClipboard,
                onDismiss = ::finishWithoutChange,
            )
        }
    }

    /** Reads the selected text, preferring the HTML/styled extra and falling back to the plain one. */
    private fun readSelection(intent: Intent): String {
        val text = intent.getCharSequenceExtra(Intent.EXTRA_PROCESS_TEXT)
        return text?.toString()?.trim().orEmpty()
    }

    private fun configureTranslucentWindow() {
        window.apply {
            setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
            setLayout(WindowManager.LayoutParams.MATCH_PARENT, WindowManager.LayoutParams.MATCH_PARENT)
            setGravity(Gravity.BOTTOM)
            setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.LOLLIPOP) {
                statusBarColor = Color.TRANSPARENT
                navigationBarColor = Color.TRANSPARENT
            }
        }
        // A tap outside the sheet is handled by the scrim's onDismiss, but keep this as a safety net.
        setFinishOnTouchOutside(true)
    }

    /** Hands [replacement] back to the host so it overwrites the user's selection, then closes. */
    private fun finishWithReplacement(replacement: String) {
        if (replacement.isBlank()) {
            finishWithoutChange()
            return
        }
        val result = Intent().putExtra(Intent.EXTRA_PROCESS_TEXT, replacement)
        setResult(Activity.RESULT_OK, result)
        finish()
    }

    private fun copyToClipboard(text: String) {
        if (text.isBlank()) return
        val clipboard = getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        clipboard.setPrimaryClip(ClipData.newPlainText("Nexus", text))
        // Android 13+ shows its own copy confirmation; only toast on older versions.
        if (Build.VERSION.SDK_INT <= Build.VERSION_CODES.S_V2) {
            Toast.makeText(this, "Copied", Toast.LENGTH_SHORT).show()
        }
    }

    /** Close without returning a result; the host keeps the original selection. */
    private fun finishWithoutChange() {
        setResult(Activity.RESULT_CANCELED)
        finish()
    }
}

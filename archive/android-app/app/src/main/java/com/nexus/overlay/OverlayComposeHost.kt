package com.nexus.overlay

import android.content.Context
import android.view.View
import androidx.compose.runtime.Composable
import androidx.compose.ui.platform.ComposeView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.LifecycleRegistry
import androidx.lifecycle.ViewModelStore
import androidx.lifecycle.ViewModelStoreOwner
import androidx.lifecycle.setViewTreeLifecycleOwner
import androidx.lifecycle.setViewTreeViewModelStoreOwner
import androidx.savedstate.SavedStateRegistry
import androidx.savedstate.SavedStateRegistryController
import androidx.savedstate.SavedStateRegistryOwner
import androidx.savedstate.setViewTreeSavedStateRegistryOwner

/**
 * A self-contained lifecycle/savedState/viewModelStore owner for a Compose view that lives inside a
 * raw [android.view.WindowManager] overlay rather than an Activity.
 *
 * Jetpack Compose refuses to compose a [ComposeView] unless the view tree exposes a
 * [LifecycleOwner], a [ViewModelStoreOwner] and a [SavedStateRegistryOwner]. An overlay added via
 * `WindowManager.addView` has none of these, so this host provides minimal, correct implementations
 * and wires them onto the view tree.
 *
 * Call [attach] right before adding the view to the window and [detach] right after removing it.
 */
internal class OverlayComposeHost(
    context: Context,
    content: @Composable () -> Unit,
) : LifecycleOwner, ViewModelStoreOwner, SavedStateRegistryOwner {

    private val lifecycleRegistry = LifecycleRegistry(this)
    private val savedStateController = SavedStateRegistryController.create(this)
    private val store = ViewModelStore()

    override val lifecycle: Lifecycle get() = lifecycleRegistry
    override val viewModelStore: ViewModelStore get() = store
    override val savedStateRegistry: SavedStateRegistry get() = savedStateController.savedStateRegistry

    val view: ComposeView = ComposeView(context).apply {
        setViewTreeLifecycleOwner(this@OverlayComposeHost)
        setViewTreeViewModelStoreOwner(this@OverlayComposeHost)
        setViewTreeSavedStateRegistryOwner(this@OverlayComposeHost)
        setContent(content)
    }

    /** Move the host to RESUMED. Invoke immediately before `WindowManager.addView(view, params)`. */
    fun attach() {
        if (lifecycleRegistry.currentState == Lifecycle.State.INITIALIZED) {
            savedStateController.performRestore(null)
        }
        lifecycleRegistry.currentState = Lifecycle.State.RESUMED
    }

    /** Move the host to DESTROYED and release ViewModels. Invoke right after removing the view. */
    fun detach() {
        if (lifecycleRegistry.currentState == Lifecycle.State.DESTROYED) return
        lifecycleRegistry.currentState = Lifecycle.State.DESTROYED
        store.clear()
        (view.parent as? android.view.ViewGroup)?.let { /* already removed by caller */ }
        view.visibility = View.GONE
    }
}

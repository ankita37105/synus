// The file shown in the right-side preview panel (a full-screen sheet on phones). Shared so a file
// card anywhere (the chat, the Files panel) can open it, and the chat can open it by itself when the
// agent creates a web page during a run you are watching.
import type { FileInfo } from '$lib/api/types';

class Preview {
	file = $state<FileInfo | null>(null);
	/** opened by the app (agent created it), not by a click */
	auto = $state(false);

	show(f: FileInfo, opts: { auto?: boolean } = {}) {
		this.file = f;
		this.auto = !!opts.auto;
	}
	close() {
		this.file = null;
		this.auto = false;
	}
}

export const preview = new Preview();

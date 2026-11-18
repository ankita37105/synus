package link

import (
	"strings"
	"testing"
)

const echoWrapped = "<untrusted_tool_result source=\"browser_vault\">\nDATA {\"a\": 1}\n</untrusted_tool_result>"

func TestScrubEchoedToolOutputComplete(t *testing.T) {
	in := "I'll check your vault.\n" + echoWrapped + "\nLogin saved" +
		"\n\n[Tool loop warning: same_tool; count=3; stop repeating]\nDone."
	got := scrubEchoedToolOutput(in)
	for _, bad := range []string{"untrusted_tool_result", "DATA", "Tool loop"} {
		if strings.Contains(got, bad) {
			t.Fatalf("%q left in %q", bad, got)
		}
	}
	if !strings.Contains(got, "I'll check your vault.") || !strings.Contains(got, "Login saved") || !strings.Contains(got, "Done.") {
		t.Fatalf("assistant text lost: %q", got)
	}
	if plain := " keep  me\n"; scrubEchoedToolOutput(plain) != plain {
		t.Fatal("clean text must be untouched")
	}
}

func TestEchoScrubberSplitAcrossChunks(t *testing.T) {
	full := "Before. " + echoWrapped + "\nAfter [Tool loop warning: x; count=2; y]\nEnd < 5 [ok]"
	for size := 1; size <= 9; size++ {
		var s echoScrubber
		var out strings.Builder
		for i := 0; i < len(full); i += size {
			out.WriteString(s.feed(full[i:min(i+size, len(full))]))
		}
		out.WriteString(s.flush())
		want := "Before.After End < 5 [ok]"
		if got := strings.ReplaceAll(out.String(), "\n", ""); strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(want, " ", "") {
			t.Fatalf("size %d: got %q", size, out.String())
		}
	}
}

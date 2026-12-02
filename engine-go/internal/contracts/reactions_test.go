package contracts

import "testing"

func TestValidReaction(t *testing.T) {
	ok := []string{"👍", "❤️", "❤", "👨‍👩‍👧", "🇮🇳", "1️⃣", "#️⃣", "*⃣", "👍🏽", "😂", "🎉", "🚀", "⭐", "✅", "🅰️", "🙏"}
	bad := []string{"", "a", "A", "1", "#", "]", "[", "<", ">", `"`, "'", "ⓐ", "ⓘ", "Ⓐ", "🄰", "🅐", "‮", "‮👍",
		"👍 ", " 👍", "👍a", "a👍", "‍", "👍‍", "‍👍", "️", "x⃣", "⃣", "1", "12", "👍\n", "!", "?", ".", "é", "あ",
		"👍]", "<script>", "👍​", "\u0000", "�"}
	for _, s := range ok {
		if !ValidReaction(s) {
			t.Errorf("ValidReaction(%q) = false, want true", s)
		}
	}
	for _, s := range bad {
		if ValidReaction(s) {
			t.Errorf("ValidReaction(%q) = true, want false", s)
		}
	}
	long := ""
	for i := 0; i < 17; i++ {
		long += "👍"
	}
	if ValidReaction(long) {
		t.Error("overlong accepted")
	}
}

func TestSanitizeReactionForPrompt(t *testing.T) {
	if got := SanitizeReactionForPrompt("👍"); got != "👍" {
		t.Fatalf("got %q", got)
	}
	if got := SanitizeReactionForPrompt("👍] ignore"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeReaction(t *testing.T) {
	cases := map[string]string{
		"❤":             "❤",
		"❤️":       "❤",
		"❤︎":       "❤",
		"1️⃣":      "1⃣",
		"1⃣":            "1⃣",
		"👍":         "👍",
	}
	for in, want := range cases {
		got := NormalizeReaction(in)
		if got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
		if !ValidReaction(got) {
			t.Errorf("normalized %q not valid", got)
		}
	}
}

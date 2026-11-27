package session

import (
	"strings"
	"testing"
)

// Names are user-facing labels, not filenames: letters and digits from any
// script are valid, while spaces, path separators, and symbols stay out so a
// name is still one CLI argument and one URL path segment.
func TestValidNameAcceptsAnyScript(t *testing.T) {
	valid := []string{
		"session", "a.b_c-d", "A1",
		"项目-一", "日本語", "한국어", "café", "cafe\u0301", "名前_1", "Тест", "تجربة", "नमूना",
		strings.Repeat("水", 64),
	}
	for _, name := range valid {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false, want true", name)
		}
	}

	invalid := []string{
		"", "a/b", `a\b`, "a b", "a\tb", "a:b", "🙂",
		strings.Repeat("水", 65),
	}
	for _, name := range invalid {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
}

package assistant

import "testing"

func TestFormatSplitsBulletsFromProse(t *testing.T) {
	// Captured from a real Gemma 4 E2B answer.
	got := Format("I see a few items that need reordering:\n\n" +
		"*   **Baked Beans 400g (SKU-1045):** You have 11 on hand.\n" +
		"*   **Beef Jerky 50g (SKU-1024):** You have 10 on hand.\n")
	if len(got) != 3 {
		t.Fatalf("got %d blocks: %+v", len(got), got)
	}
	if got[0].Kind != BlockParagraph {
		t.Errorf("first block should be prose, got %s", got[0].Kind)
	}
	if got[1].Kind != BlockBullet {
		t.Errorf("second block should be a bullet, got %s", got[1].Kind)
	}
	if got[1].Text != "Baked Beans 400g (SKU-1045): You have 11 on hand." {
		t.Errorf("markers not stripped: %q", got[1].Text)
	}
}

// Stripping emphasis must not eat the words, or a product name disappears.
func TestFormatKeepsTheWords(t *testing.T) {
	got := Format("**Cola 500ml** is down to _three_ units.")
	if len(got) != 1 || got[0].Text != "Cola 500ml is down to three units." {
		t.Errorf("got %+v", got)
	}
}

// A lone asterisk is not emphasis, and multiplication is not markup.
func TestFormatLeavesUnpairedMarkersAlone(t *testing.T) {
	for _, s := range []string{"Margin is 3 * 4 percent", "Use the * key"} {
		got := Format(s)
		if len(got) != 1 || got[0].Text != s {
			t.Errorf("%q became %+v", s, got)
		}
	}
}

func TestFormatHandlesEmptyAndWhitespace(t *testing.T) {
	if got := Format(""); len(got) != 0 {
		t.Errorf("empty answer gave %+v", got)
	}
	if got := Format("   \n\n  "); len(got) != 0 {
		t.Errorf("whitespace answer gave %+v", got)
	}
	if got := Format("plain"); len(got) != 1 || got[0].Text != "plain" {
		t.Errorf("got %+v", got)
	}
}

// Whatever the model emits, it comes back as data, never as markup.
func TestFormatNeverProducesMarkup(t *testing.T) {
	got := Format("<script>alert(1)</script>\n* <img src=x onerror=alert(1)>")
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	// The strings pass through unchanged — escaping is the template's job, and
	// these are plain Go strings, not template.HTML.
	if got[0].Text != "<script>alert(1)</script>" {
		t.Errorf("content was altered: %q", got[0].Text)
	}
	if got[1].Kind != BlockBullet {
		t.Errorf("bullet not detected")
	}
}

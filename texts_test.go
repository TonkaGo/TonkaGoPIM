package tonkagopim

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The calls that show a text to the user.
var textPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\{\{-?[^}]*?\bt\s+("(?:[^"\\]|\\.)*")`),
	regexp.MustCompile(`\b(?:t|refuse|problem|translate|j\.translate|bundle\.Translator\(r\))\(("(?:[^"\\]|\\.)*")`),
	regexp.MustCompile(`\b(?:Text|Label|Title|PageLabel): ("(?:[^"\\]|\\.)*")`),
}

func TestTextsAreTranslated(t *testing.T) {
	texts := map[string]bool{}
	for _, text := range fieldMessages {
		texts[text] = true
	}
	texts["The value is not valid."] = true
	for _, pattern := range []string{"*.go", "importer/*.go", "admin/templates/*.html", "admin/static/*.js"} {
		paths, err := filepath.Glob(pattern)
		if err != nil || len(paths) == 0 {
			t.Fatal(pattern, err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			content, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, expression := range textPatterns {
				for _, match := range expression.FindAllSubmatch(content, -1) {
					var text string
					if err := json.Unmarshal(match[1], &text); err != nil {
						t.Fatal(path, string(match[1]), err)
					}
					texts[text] = true
				}
			}
		}
	}
	placeholder := regexp.MustCompile(`%[sd]`)
	for text := range texts {
		row, known := labels()[text]
		if !known {
			t.Errorf("not translated: %q", text)
			continue
		}
		for i, translation := range row {
			if translation == "" || strings.Join(placeholder.FindAllString(text, -1), "") != strings.Join(placeholder.FindAllString(translation, -1), "") {
				t.Errorf("%s of %q = %q", labelLanguages[i], text, translation)
			}
		}
	}
	for text := range labels() {
		if !texts[text] {
			t.Errorf("unused translation: %q", text)
		}
	}
}

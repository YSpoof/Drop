package web

import (
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/yspoof/templstack/ui/uitest"
)

var (
	themeBlock  = regexp.MustCompile(`(?s)@plugin "\./daisyui-theme\.mjs" \{(.*?)\n\}`)
	themeName   = regexp.MustCompile(`name: "(\w+)"`)
	themeColour = regexp.MustCompile(`--(?:color-)?([\w-]+): #([0-9a-f]{6});`)
)

// themes reads the colours of each theme from the stylesheet, by their names in
// class names, such as base-100 and primary-text.
func themes(t *testing.T) map[string]map[string]string {
	t.Helper()
	css, err := os.ReadFile("styles/app.css")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]map[string]string{}
	for _, block := range themeBlock.FindAllStringSubmatch(string(css), -1) {
		colours := map[string]string{}
		for _, colour := range themeColour.FindAllStringSubmatch(block[1], -1) {
			colours[colour[1]] = colour[2]
		}
		found[themeName.FindStringSubmatch(block[1])[1]] = colours
	}
	if len(found) != 2 {
		t.Fatalf("%d themes, want light and dark", len(found))
	}
	return found
}

// luminance is the relative luminance that WCAG 2 defines.
func luminance(t *testing.T, colour string) float64 {
	t.Helper()
	rgb, err := strconv.ParseUint(colour, 16, 32)
	if err != nil {
		t.Fatalf("colour %q: %v", colour, err)
	}
	linear := func(shift uint) float64 {
		c := float64(rgb>>shift&0xff) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(16) + 0.7152*linear(8) + 0.0722*linear(0)
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	x, y := luminance(t, a), luminance(t, b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

func TestContrast(t *testing.T) {
	const text, graphic = 4.5, 3.0
	pairs := []struct {
		front string
		backs string
		least float64
	}{
		{"base-content", "base-100 base-200 base-300 primary-soft", text},
		{"muted", "base-100 base-200 base-300 primary-soft", text},
		{"primary-text", "base-100 base-200 primary-soft", text},
		{"success-text", "base-100 base-200 success-soft", text},
		{"warning-text", "base-100 base-200 warning-soft", text},
		{"error-text", "base-100 base-200 error-soft", text},
		{"primary-content", "primary", text},
		{"neutral-content", "neutral", text},
		{"error-content", "error", text},
		{"control", "base-100 base-200", graphic},
	}
	for name, colours := range themes(t) {
		for _, pair := range pairs {
			for back := range strings.FieldsSeq(pair.backs) {
				if got := contrast(t, colours[pair.front], colours[back]); got < pair.least {
					t.Errorf("%s: %s on %s: %.2f, want at least %.1f", name, pair.front, back, got, pair.least)
				}
			}
		}
	}
}

func TestContrastFormula(t *testing.T) {
	if got := contrast(t, "000000", "ffffff"); math.Abs(got-21) > 0.001 {
		t.Errorf("black on white: %.3f, want 21", got)
	}
	if got := contrast(t, "767676", "ffffff"); math.Abs(got-4.54) > 0.01 {
		t.Errorf("#767676 on white: %.3f, want 4.54", got)
	}
}

func TestThemeColour(t *testing.T) {
	page := uitest.New(t, Handler()).Get("/").Clean()
	for name, colours := range themes(t) {
		want := `<meta name="theme-color" content="#` + colours["base-200"] + `" media="(prefers-color-scheme: ` + name + `)"`
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s", want)
		}
	}
}

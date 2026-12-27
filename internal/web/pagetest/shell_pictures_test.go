package pagetest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// pictures is where the pictures of the screens go, for a check by eye.
const pictures = "../../../.tmp/shots"

func (p *feedPage) picture(name string) {
	p.t.Helper()
	enginetest.Eval[any](p.t, p.Page, "document.fonts.ready.then(() => null)")
	p.do("")
	// The colours change over a moment after the scheme.
	p.do("await Promise.all(document.getAnimations().filter((each) => each instanceof CSSTransition).map(({finished}) => finished))")
	p.capture(name)
}

// capture also works on a page without scripts.
func (p *feedPage) capture(name string) {
	p.t.Helper()
	image, err := chromedp.Run(p.Context(), chromedp.CaptureScreenshot())
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.MkdirAll(pictures, 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pictures, name+".png"), image, 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// TestShellPictures writes a picture of each screen in both sizes and schemes.
func TestShellPictures(t *testing.T) {
	page := openScreens(t)
	for _, screen := range allScreens() {
		for _, width := range screen.pictureWidths() {
			if !screen.exists(width) {
				continue
			}
			t.Run(fmt.Sprint(screen.name, "/", width), func(t *testing.T) {
				p := &feedPage{page.Page, t}
				p.resize(width)
				p.show(screen)
				for _, scheme := range []string{"light", "dark"} {
					emulateScheme(t, p.Page, scheme)
					p.picture(fmt.Sprintf("%s-%s-%d", screen.name, scheme, width))
				}
			})
		}
	}
}

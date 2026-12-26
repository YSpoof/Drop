package pagetest

import (
	"encoding/json/v2"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

// audit looks at the shown screen with testdata/audit/audit.js.
func (p *feedPage) audit(options string) []string {
	p.t.Helper()
	script, err := os.ReadFile("testdata/audit/audit.js")
	if err != nil {
		p.t.Fatal(err)
	}
	return enginetest.Eval[[]string](p.t, p.Page, strings.TrimSuffix(strings.TrimSpace(string(script)), ";")+"("+options+")")
}

func (p *feedPage) emulate(features ...*emulation.MediaFeature) {
	p.t.Helper()
	if _, err := chromedp.Call(p.Context(), emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: features}); err != nil {
		p.t.Fatal(err)
	}
}

// Covers "Window sizes and enlarged text", "Readable text", "Reduced motion" and
// the touch areas of "Controls" for every screen and sheet: nothing is cut,
// covered, too small, too pale or wider than the window, and nothing moves.
func TestEveryScreen(t *testing.T) {
	page := openScreens(t)
	sizes := []struct{ width, height, percent int64 }{
		{320, 568, 100}, {380, 800, 100}, {1280, 800, 100}, {380, 800, 200}, {1280, 800, 200}, {320, 568, 200},
	}
	for _, screen := range allScreens() {
		t.Run(screen.name, func(t *testing.T) {
			p := &feedPage{page.Page, t}
			p.emulate()
			p.resize(380)
			p.show(screen)
			isGone := false
			for _, size := range sizes {
				if size.width == 320 && size.percent == 200 {
					p.pass(7000) // A message leaves no room beside it, for as long as it stays.
					isGone = screen.isMessage()
				}
				run(t, p.Page, chromedp.EmulateViewport(size.width, size.height))
				p.do(fmt.Sprintf(`document.documentElement.style.fontSize = "%d%%"`, size.percent))
				if !isGone {
					p.wantShown(screen)
				}
				for _, scheme := range []string{"light", "dark"} {
					if size.percent != 100 && scheme == "dark" {
						continue
					}
					p.emulate(&emulation.MediaFeature{Name: "prefers-color-scheme", Value: scheme})
					p.do("")
					for _, problem := range p.audit(fmt.Sprintf("{colours: %t}", size.percent == 100)) {
						t.Errorf("%dx%d, %d%%, %s: %s", size.width, size.height, size.percent, scheme, problem)
					}
				}
			}
			p.emulate(&emulation.MediaFeature{Name: "prefers-reduced-motion", Value: "reduce"})
			p.do("")
			for _, problem := range p.audit("{motion: true}") {
				t.Errorf("reduced motion: %s", problem)
			}
		})
	}
}

// part is an element as a screen reader finds it.
type part struct {
	role, name string
	level      float64
	modal      bool
	inRow      bool // it stands in a list
}

// parts returns what the accessibility tree holds, in the order of the page.
func (p *feedPage) parts() []part {
	p.t.Helper()
	tree, err := chromedp.Call(p.Context(), accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
	if err != nil {
		p.t.Fatal(err)
	}
	byID := map[accessibility.NodeID]*accessibility.Node{}
	for _, node := range tree.Nodes {
		byID[node.NodeID] = node
	}
	textOf := func(value *accessibility.Value) string {
		if value == nil {
			return ""
		}
		var decoded any
		if err := json.Unmarshal(value.Value, &decoded); err != nil {
			p.t.Fatal(err)
		}
		return fmt.Sprint(decoded)
	}
	var found []part
	var walk func(node *accessibility.Node, inRow bool)
	walk = func(node *accessibility.Node, inRow bool) {
		if node == nil {
			return
		}
		if !node.Ignored {
			this := part{role: textOf(node.Role), name: textOf(node.Name), inRow: inRow}
			inRow = inRow || this.role == "listitem"
			for _, property := range node.Properties {
				switch property.Name {
				case accessibility.PropertyNameLevel:
					this.level, _ = strconv.ParseFloat(textOf(property.Value), 64)
				case accessibility.PropertyNameModal:
					this.modal = textOf(property.Value) == "true"
				}
			}
			found = append(found, this)
		}
		for _, id := range node.ChildIDs {
			walk(byID[id], inRow)
		}
	}
	walk(tree.Nodes[0], false)
	return found
}

// rowItems returns the item of each visible button in the rows of the trays: the
// name of a file or folder, and the beginning of a text.
func (p *feedPage) rowItems() []string {
	p.t.Helper()
	return enginetest.Eval[[]string](p.t, p.Page, `Array.from(document.querySelectorAll("#trays li button"))
		.filter((button) => button.checkVisibility({visibilityProperty: true}))
		.map((button) => button.closest("li").querySelector("[data-part=name], [data-part=text]").textContent.trim().split("\n")[0].slice(0, 40))`)
}

// catalogWords returns every text of the catalog that can begin a name: no name
// of a package, no tag of a field and no key.
func catalogWords(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../text/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no catalog", err)
	}
	var words []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var look func(node ast.Node) bool
		look = func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.ImportSpec, *ast.StructType:
				return false
			case *ast.KeyValueExpr:
				ast.Inspect(node.Value, look)
				return false
			}
			if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				if word, err := strconv.Unquote(literal.Value); err == nil && len(word) > 2 && !strings.HasPrefix(word, "{") {
					words = append(words, word)
				}
			}
			return true
		}
		ast.Inspect(file, look)
	}
	return words
}

var controlRoles = []string{"button", "link", "textbox", "switch", "radio", "tab", "checkbox", "combobox", "menuitem", "progressbar"}

// Covers the names of "Controls", and headings, landmarks and dialogs, from the
// accessibility tree of every screen and sheet.
func TestNamesForScreenReaders(t *testing.T) {
	page := openScreens(t)
	words := catalogWords(t)
	for _, screen := range allScreens() {
		for _, width := range widths {
			if !screen.exists(width) {
				continue
			}
			t.Run(fmt.Sprint(screen.name, "/", width), func(t *testing.T) {
				p := &feedPage{page.Page, t}
				p.resize(width)
				p.show(screen)
				isModal := p.is(`document.querySelector("dialog:modal") !== null`)
				names := map[string]int{}
				landmarks := map[string]int{}
				level, dialogs := 0.0, 0
				var inRows []string
				for _, each := range p.parts() {
					switch {
					case slices.Contains(controlRoles, each.role):
						names[each.role+" "+each.name]++
						if each.inRow && each.role == "button" {
							inRows = append(inRows, each.name)
						}
						isOther := each.role == "link" && strings.HasPrefix(each.name, "http") ||
							len(each.name) == 1 && each.name >= "0" && each.name <= "9" ||
							slices.Contains([]string{"Fotos Viagem", "Recibos", "Praia", "Trilha"}, each.name)
						if !isOther && !slices.ContainsFunc(words, func(word string) bool { return strings.HasPrefix(each.name, word) }) {
							t.Errorf("the %s %q has no name of the catalog", each.role, each.name)
						}
					case each.role == "heading":
						if each.level > level+1 && !(isModal && level == 0 && each.level == 2) {
							t.Errorf("the heading %q of level %v follows level %v", each.name, each.level, level)
						}
						if each.name == "" || each.level == 1 && level > 0 {
							t.Errorf("the heading %q of level %v", each.name, each.level)
						}
						level = each.level
					case each.role == "dialog":
						dialogs++
						if each.name == "" || !each.modal {
							t.Errorf("the dialog %q is modal: %v", each.name, each.modal)
						}
					case each.role == "main" || each.role == "banner":
						landmarks[each.role]++
					}
				}
				if !isModal { // Nothing can reach the rows behind a sheet.
					items := p.rowItems()
					if len(items) != len(inRows) {
						t.Errorf("a screen reader finds %d buttons in the rows, and %d are visible", len(inRows), len(items))
					}
					for i, item := range items[:min(len(items), len(inRows))] {
						if !strings.Contains(inRows[i], item) {
							t.Errorf("the button %q does not name its item %q", inRows[i], item)
						}
					}
				}
				for name, count := range names {
					if count > 1 {
						t.Errorf("%d controls are a %s", count, name)
					}
				}
				if isModal && dialogs != 1 || !isModal && (landmarks["main"] != 1 || landmarks["banner"] != 1 || level == 0) {
					t.Errorf("%d dialogs, landmarks %v, last heading of level %v", dialogs, landmarks, level)
				}
			})
		}
	}
}

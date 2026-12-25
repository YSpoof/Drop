package enginetest_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const maxLines = 800

// What can hold the opening of a comment or the word import: strings and
// escapes, which also occur in regular expressions.
const literals = `\\.|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|` + "`(?:\\\\(?s:.)|[^`\\\\])*`"

var (
	comments = regexp.MustCompile(`//[^\n]*|/\*(?s:.*?)\*/|` + literals)
	// The specifiers of import and export statements and of import(). Literals
	// match too, so that their text is skipped.
	imports = regexp.MustCompile(
		`\bimport\b(?:[\w$\s,*{}]*?\bfrom\b)?\s*["']([^"'\n]*)["']` +
			`|\bexport\s*(?:\*(?:\s*as\s+[\w$]+)?|\{[^{}]*\})\s*from\s*["']([^"'\n]*)["']` +
			"|\\bimport\\s*\\(\\s*[\"'`]([^\"'`\\n]*)" +
			"|" + literals)
	newPromise = regexp.MustCompile(`\bnew\s+Promise\b`)
)

// specifiers returns what the code imports from.
func specifiers(code []byte) []string {
	code = comments.ReplaceAllFunc(code, func(match []byte) []byte {
		if match[0] == '/' {
			return []byte(" ")
		}
		return match
	})
	var found []string
	for _, match := range imports.FindAllSubmatch(code, -1) {
		for _, group := range match[1:] {
			if group != nil {
				found = append(found, string(group))
			}
		}
	}
	return found
}

// brokenRules returns what the modules below the root of fsys break of the
// rules of the code.
func brokenRules(fsys fs.FS) ([]string, error) {
	var broken []string
	err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path.Ext(name) != ".js" {
			return err
		}
		code, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		for _, spec := range specifiers(code) {
			if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
				broken = append(broken, fmt.Sprintf("%s: import of %q is not relative", name, spec))
			}
		}
		lines := bytes.Count(code, []byte("\n"))
		if len(code) > 0 && !bytes.HasSuffix(code, []byte("\n")) {
			lines++
		}
		if lines > maxLines {
			broken = append(broken, fmt.Sprintf("%s: %d lines, at most %d", name, lines, maxLines))
		}
		if newPromise.Match(code) {
			broken = append(broken, name+": new Promise, use Promise.withResolvers")
		}
		return nil
	})
	return broken, err
}

func TestRules(t *testing.T) {
	for _, modules := range []string{"../assets/js", "../assets/ui"} {
		broken, err := brokenRules(os.DirFS(modules))
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range broken {
			t.Errorf("%s/%s", modules, b)
		}
	}
}

func TestRulesFind(t *testing.T) {
	for name, c := range map[string]struct {
		code, want string
	}{
		"bare import":   {`import {a} from "lib";`, `"lib" is not relative`},
		"side effects":  {`import "https://example.com/x.js";`, `"https://example.com/x.js" is not relative`},
		"default":       {`import a, * as b from 'lib';`, `"lib" is not relative`},
		"many lines":    {"import {\n  a, // the first\n  b,\n} from '/js/x.js';", `"/js/x.js" is not relative`},
		"export from":   {`export * from "lib";`, `"lib" is not relative`},
		"export names":  {"export {\n  a as b,\n} from \"lib\";", `"lib" is not relative`},
		"dynamic":       {`const x = await import("lib");`, `"lib" is not relative`},
		"after strings": {`const a = "/*", b = import("lib"); /* end */`, `"lib" is not relative`},
		"after regexp":  {"a.replace(/\\/*$/, \"\");\nimport \"lib\";\n/** end */", `"lib" is not relative`},
		"too long":      {strings.Repeat("\n", maxLines) + "x", "801 lines"},
		"new promise":   {`const p = new Promise((done) => done());`, "new Promise"},
		"longest":       {strings.Repeat("\n", maxLines), ""},
		"JSDoc after an export": {code: `export class A extends Error {
  /**
   * @param {"space" | "write"} reason from "lib"
   * @param {import("lib").B} b
   */
  constructor(reason, b) {}
}`},
		"comments": {code: "// import \"lib\";\n/*\nimport a from \"lib\";\nimport(\"lib\");\n*/"},
		"strings": {code: `const a = 'import b from "lib"';
const c = "call import('lib')";
const d = ` + "`\nimport \"lib\";\n`" + `;
export const e = {from: "lib", import: "lib"};
log("import", "lib");`},
		"allowed": {code: `import {a} from "./a.js";
import "../b.js";
export {c} from "./c.js";
export const d = "from";
export function e() { return Array.from("from"); }
const f = () => import("./f.js");
const g = (h) => import(` + "`../g/${h}`" + `);
const url = new URL("./w.js", import.meta.url);
const {promise} = Promise.withResolvers();`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "module.js"), []byte(c.code), 0o600); err != nil {
				t.Fatal(err)
			}
			broken, err := brokenRules(os.DirFS(dir))
			if err != nil {
				t.Fatal(err)
			}
			if c.want == "" && len(broken) != 0 {
				t.Errorf("broken: %q", broken)
			}
			if c.want != "" && !slices.ContainsFunc(broken, func(b string) bool { return strings.Contains(b, c.want) }) {
				t.Errorf("no %q in %q", c.want, broken)
			}
		})
	}
}

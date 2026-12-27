package text

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// TestScriptCodes lists the codes of the specs a second time, on purpose: a
// code that ScriptTexts forgets fails here.
func TestScriptCodes(t *testing.T) {
	texts := ScriptTexts()
	for _, family := range []struct {
		name  string
		words map[string]string
		codes []string
	}{
		{"fail", texts.Fail, []string{
			"read", "changed", "write", "space", "size", "name", "inUse", "protocol",
			"sessionEnded", "noLongerOffered",
		}},
		{"sent", texts.Sent, []string{
			"offered", "queued", "sending", "sent", "delivered", "declined", "failed",
		}},
		{"download", texts.Download, []string{
			"available", "pulled", "receiving", "interrupted", "done", "failed", "dismissed",
		}},
		{"command", texts.Command, []string{
			"state", "text", "unsupported", "share", "fileLimit", "zipLimit", "invalid",
		}},
		{"missing", texts.Missing, []string{"secureContext", "webRtc", "language"}},
		{"added", texts.Added, []string{"read", "name", "watch", "duplicate"}},
	} {
		unknown := family.words["unknown"]
		if unknown == "" {
			t.Errorf("%s: no words for an unknown code", family.name)
		}
		for _, code := range family.codes {
			if got := family.words[code]; got == "" || got == unknown {
				t.Errorf("%s[%q] = %q", family.name, code, got)
			}
		}
	}

	for _, reason := range []string{"space", "changed", "inUse", "share"} {
		if texts.Advice[reason] == "" {
			t.Errorf("no advice for %q", reason)
		}
	}
	check(t, "Advice(unknown)", Advice("unknown"), "")
}

// TestStreamedDownloadWords compares with the sentences of web-ui and
// design.md D5 of the change v2-web-app.
func TestStreamedDownloadWords(t *testing.T) {
	const refused = "O navegador não começou o download. Permita vários downloads neste site."
	texts, trays := ScriptTexts(), NewTrayTexts()
	check(t, "note[interrupted]", texts.Note["interrupted"],
		"O download foi interrompido. Se um arquivo ficou na pasta de downloads, ele está incompleto, "+
			"mesmo que o navegador mostre que terminou.")
	check(t, "noteDone[interrupted]", texts.NoteDone["interrupted"],
		"O novo download não terminou. Se ele deixou um arquivo na pasta de downloads, "+
			"esse arquivo está incompleto. O do download anterior está completo.")
	check(t, "note[refused]", texts.Note["refused"], refused)
	check(t, "noteDone[refused]", texts.NoteDone["refused"], refused)
	check(t, "OfferedNote(unknown)", OfferedNote("unknown"), "")
	check(t, "DoneNote(unknown)", DoneNote("unknown"), "")

	check(t, "ActionDownloadAgain", ActionDownloadAgain, "Baixar de novo")
	check(t, "DownloadsStopped", DownloadsStopped,
		"Se um download foi interrompido, baixe de novo quando a conexão voltar.")
	check(t, "notices[downloadInterrupted]", NewShellTexts().Notices["downloadInterrupted"].Text,
		"O download foi interrompido.")
	check(t, "memoryLimit", trays.MemoryLimit, "Esta janela só recebe até {size} por vez. "+
		"Para receber mais, use uma janela normal de um navegador atualizado ou o aplicativo para computador.")
	check(t, "command[fileLimit]", texts.Command["fileLimit"],
		"Este arquivo é grande demais para esta janela. "+
			"Use uma janela normal de um navegador atualizado ou o aplicativo para computador.")
	check(t, "command[zipLimit]", texts.Command["zipLimit"],
		"Estes arquivos juntos são grandes demais para esta janela. Baixe menos de cada vez, "+
			"ou use uma janela normal de um navegador atualizado ou o aplicativo para computador.")
	check(t, "advice[inUse]", texts.Advice["inUse"], "Feche o outro programa que recebe o arquivo.")
}

func TestScriptPlaces(t *testing.T) {
	texts := ScriptTexts()
	check(t, "SizeProgress", texts.SizeProgress, "{done} de {total}")
	check(t, "Failed", texts.Failed, "falhou: {reason}")
	check(t, "Files.One", texts.Files.One, "{n} arquivo")
	check(t, "Files.Many", texts.Files.Many, "{n} arquivos")
	check(t, "Items.One", texts.Items.One, "{n} item")
	check(t, "Items.Many", texts.Items.Many, "{n} itens")
	for code, words := range texts.Added {
		if !strings.Contains(words, "{path}") {
			t.Errorf("added[%q] = %q has no {path}", code, words)
		}
	}
}

func TestForbiddenWords(t *testing.T) {
	for name, literals := range catalogLiterals(t) {
		for _, literal := range literals {
			if forbidden.MatchString(literal) {
				t.Errorf("%s: %q: Drop says dispositivo and código, never aparelho or PIN", name, literal)
			}
		}
	}
}

var forbidden = regexp.MustCompile(`(?i)aparelho|\bpins?\b`)

// TestWebRepeatsNothing keeps the files of the web app from writing a sentence
// of the shared catalog a second time.
func TestWebRepeatsNothing(t *testing.T) {
	// A sentence or a label, as opposed to a code or an import path.
	wording := func(s string) bool {
		return betweenLetters.MatchString(s) || strings.IndexFunc(s, unicode.IsUpper) == 0
	}
	normal := func(s string) string { return strings.TrimRight(strings.ToLower(s), ".…") }

	shared := map[string]string{}
	web := map[string][]string{}
	for name, literals := range catalogLiterals(t) {
		for _, literal := range literals {
			switch {
			case !wording(literal):
			case strings.HasPrefix(name, "web"):
				web[name] = append(web[name], literal)
			default:
				shared[normal(literal)] = name
			}
		}
	}
	if len(shared) == 0 || len(web) == 0 {
		t.Fatal("no string found")
	}
	for name, literals := range web {
		for _, literal := range literals {
			if other, ok := shared[normal(literal)]; ok {
				t.Errorf("%s repeats %q of %s", name, literal, other)
			}
		}
	}
}

// catalogLiterals returns the string literals of each file of the package that
// is not a test.
func catalogLiterals(t *testing.T) map[string][]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	literals := map[string][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if literal, ok := n.(*ast.BasicLit); ok && literal.Kind == token.STRING {
				s, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				literals[name] = append(literals[name], s)
			}
			return true
		})
	}
	return literals
}

var (
	// betweenLetters finds a space between two letters, which only words for
	// the user have in a script.
	betweenLetters = regexp.MustCompile(`\p{L} \p{L}`)
	// scriptToken finds what a module can hold quotes in: comments, strings,
	// and regular expressions, which are known by what stands before them.
	scriptToken = regexp.MustCompile(`//[^\n]*` +
		`|/\*(?s:.*?)\*/` +
		`|"(?:\\.|[^"\\\n])*"` +
		`|'(?:\\.|[^'\\\n])*'` +
		"|`(?:\\\\.|[^`\\\\])*`" +
		`|(?:[=(,:!&|?;\[{]|=>|\breturn)[ \t]*/(?:\\.|\[(?:\\.|[^\]\\\n])*\]|[^/*\\\[\n])` +
		`(?:\\.|\[(?:\\.|[^\]\\\n])*\]|[^/\\\[\n])*/`)
	placeholder = regexp.MustCompile(`\$\{[^}]*\}`)
)

// scriptSentences returns the string literals of a module that hold words for
// the user. Comments and calls of the console do not count, and neither does
// what a template literal puts in its places.
func scriptSentences(source string) []string {
	var found []string
	for _, at := range scriptToken.FindAllStringIndex(source, -1) {
		literal := source[at[0]:at[1]]
		if !strings.ContainsRune("\"'`", rune(literal[0])) {
			continue
		}
		line := source[strings.LastIndexByte(source[:at[0]], '\n')+1 : at[0]]
		content := placeholder.ReplaceAllString(literal[1:len(literal)-1], "{}")
		if !strings.Contains(line, "console.") && betweenLetters.MatchString(content) {
			found = append(found, content)
		}
	}
	return found
}

func TestScriptSentences(t *testing.T) {
	source := "// The sender's file is \"not a sentence\".\n" +
		"/* Nor is 'this one'. */\n" +
		"const quote = /[\"'] a b/g, url = \"https://x\"; // it's fine\n" +
		"console.log(\"feed event\", event);\n" +
		"const a = `${size(done)} B`, b = `translate(${x}px, ${y}px)`, c = \"drop:toasts\";\n" +
		"show(\"Link copiado\"); show('Sem conexão agora');\n" +
		"show(`${n} arquivos não chegaram`);\n"
	want := []string{"Link copiado", "Sem conexão agora", "{} arquivos não chegaram"}
	if got := scriptSentences(source); !slices.Equal(got, want) {
		t.Errorf("scriptSentences = %q, want %q", got, want)
	}
}

func TestNoSentencesInScripts(t *testing.T) {
	files, err := filepath.Glob("../web/assets/ui/*.js")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no script of the interface found")
	}
	for _, name := range files {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, sentence := range scriptSentences(string(source)) {
			t.Errorf("%s: %q belongs in the text catalog", name, sentence)
		}
	}
}

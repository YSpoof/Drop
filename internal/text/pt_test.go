package text

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCodes(t *testing.T) {
	join := func(code string) string { return JoinFailed(code, 60) }
	added := func(code string) string { return AddedProblem(code, "a.txt") }
	for _, family := range []struct {
		name     string
		sentence func(string) string
		codes    []string
	}{
		{"FailReason", FailReason, []string{
			"read", "changed", "write", "space", "size", "name", "inUse", "protocol",
		}},
		{"JoinFailed", join, []string{"invalid", "away", "busy", "state", "rateLimited"}},
		{"SessionEnded", SessionEnded, []string{
			"ended", "lost", "unreachable", "updateNeeded", "replaced", "joinFailed",
			"serverUnreachable", "serverUnsupported", "noCode",
		}},
		{"LinkState", LinkState, []string{
			"connecting", "connected", "reconnecting", "waiting", "ended",
		}},
		{"WaitingReason", WaitingReason, []string{"unreachable", "updateNeeded", "left"}},
		{"SentState", SentState, []string{
			"offered", "queued", "sending", "sent", "delivered", "declined", "failed",
		}},
		{"DownloadState", DownloadState, []string{
			"available", "pulled", "receiving", "interrupted", "done", "failed", "dismissed",
		}},
		{"AddedProblem", added, []string{"read", "watch", "duplicate"}},
	} {
		unknown := family.sentence("unknown")
		if unknown == "" {
			t.Errorf("%s: no sentence for an unknown code", family.name)
		}
		for _, code := range family.codes {
			if got := family.sentence(code); got == "" || got == unknown {
				t.Errorf("%s(%q) = %q", family.name, code, got)
			}
		}
	}
}

func TestSentences(t *testing.T) {
	check(t, "JoinFailed", JoinFailed("rateLimited", 60), "Muitas tentativas. Aguarde 60 segundos.")
	check(t, "Failed", Failed(FailReason("space")), "falhou: não há espaço suficiente no disco")
	check(t, "ErrorLine", ErrorLine(SessionEnded("noCode")),
		"erro: Nenhum código está livre agora. Tente novamente mais tarde.")
	check(t, "ConnectFailures lost", WordsFor(ConnectFailures(), "lost"),
		"O código deixou de valer antes de os dispositivos se conectarem. Peça um código novo.")
	check(t, "UpdateThis", UpdateThis(""), "Este dispositivo precisa atualizar o Drop.")
	check(t, "UpdateThis", UpdateThis("https://x/d"),
		"Este dispositivo precisa atualizar o Drop. Baixe em https://x/d")
	check(t, "Received", Received("a (1).jpg", 2048), "Recebido: a (1).jpg (2,0 KB)")
}

func TestUsage(t *testing.T) {
	for _, flag := range []string{"--quick", "--host", "--code", "--out", "--help", "--version", "< /dev/null"} {
		if !strings.Contains(Usage, flag) {
			t.Errorf("Usage does not mention %s", flag)
		}
	}
	for line := range strings.Lines(Usage) {
		if n := len([]rune(strings.TrimSuffix(line, "\n"))); n > 80 {
			t.Errorf("usage line of %d columns: %q", n, line)
		}
	}
}

// TestNoPIN reads every string literal of the package, so that new strings are
// checked without being listed here.
func TestNoPIN(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			literal, ok := n.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			for _, word := range strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool { return r < 'A' || r > 'Z' }) {
				if word == "PIN" || word == "PINS" {
					t.Errorf("%s: %q says PIN, v2 says código", name, s)
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no string found")
	}
}

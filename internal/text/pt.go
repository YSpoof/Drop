// Package text is the Brazilian Portuguese catalog of every string that Drop
// shows to its users, with the helpers that format values and make foreign
// text safe to show. The command-line client, the web app and the desktop app
// share it, so it imports no other package of the module.
//
// The catalog is split by area: names that every screen uses are in this file,
// the rest in the pt_*.go files. A string with a value is a function. Sentences
// that stand alone start with a capital letter; reasons and item states are
// lowercase fragments that follow a label or a name. In key hints two spaces
// separate the keys, so that a narrow screen can wrap between them.
package text

// Names used on several screens.
const (
	AppName = "Drop"
	// ErrorPrefix starts every line that reports why Drop exits with code 1.
	ErrorPrefix = "erro:"
	LabelLAN    = "LAN"
)

// Menu. MenuSettings is also the title of the settings screen.
const (
	MenuPrompt   = "O que você deseja fazer?"
	MenuHost     = "Gerar um código"
	MenuJoin     = "Possuo um código"
	MenuSettings = "Configurações"
	MenuKeys     = "↑/↓ mover  enter confirmar  q sair"
)

// The code entry while a join runs: the state of the connection and the key
// hints.
const (
	ConnectingServer = "Conectando ao servidor…"
	JoiningSession   = "Entrando na sessão…"
	HostAway         = "Quem gerou o código está temporariamente desconectado. Continuando a tentar…"
	CodeJoiningKeys  = "esc voltar  ctrl+c fechar"
)

// PendingItems says in the menu how many command-line paths wait for a session.
func PendingItems(n int) string {
	return plural(n, "item será enviado", "itens serão enviados")
}

// ErrorLine is the line that reports message before Drop exits with code 1.
func ErrorLine(message string) string {
	return ErrorPrefix + " " + message
}

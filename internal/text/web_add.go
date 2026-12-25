package text

import "encoding/json/v2"

// DropTitle heads the overlay of files that are dragged over the page.
const DropTitle = "Solte para enviar"

// AddTexts are the words that the script for adding fills in.
type AddTexts struct {
	// Added is that of Scripts: the problems with a file or folder at {path}.
	Added map[string]string `json:"added"`
	// AddedMany holds the same problems of {n} files or folders.
	AddedMany map[string]string `json:"addedMany"`
	// AddedFiles says how many files were added.
	AddedFiles Plural `json:"addedFiles"`
	// DropPeer says that dropped files go to the device {name}.
	DropPeer string `json:"dropPeer"`
	// DropWaiting says the same while no other device is there.
	DropWaiting string `json:"dropWaiting"`
}

// NewAddTexts returns the words for the script for adding.
func NewAddTexts() AddTexts {
	return AddTexts{
		Added:       ScriptTexts().Added,
		AddedMany:   words(addedProblems, "read", "name", "watch"),
		AddedFiles:  Plural{"{n} arquivo adicionado", "{n} arquivos adicionados"},
		DropPeer:    "Vai para {name}",
		DropWaiting: "Fica pronto para quando o outro dispositivo entrar",
	}
}

// addedProblems is AddedProblem for {n} paths, at least two.
func addedProblems(reason string) string {
	switch reason {
	case "read":
		return "Não foi possível ler {n} itens"
	case "watch":
		return "{n} pastas serão verificadas a cada 2 segundos"
	case "name":
		return "Nomes longos demais, {n} arquivos não serão enviados"
	default:
		return "Problema com {n} itens"
	}
}

// AddTextsJSON is NewAddTexts as the page hands it to the script.
func AddTextsJSON() string {
	data, err := json.Marshal(NewAddTexts(), json.Deterministic(true))
	if err != nil {
		panic(err) // Strings and maps of strings always encode.
	}
	return string(data)
}

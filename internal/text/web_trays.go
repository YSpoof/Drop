package text

import "encoding/json/v2"

// Names of the two trays, their tabs and their empty states.
const (
	TraySent         = "Enviando"
	TrayReceived     = "Recebendo"
	TraysLabel       = "Listas de itens"
	TrayProgress     = "Progresso"
	EmptyTraySent    = "O que você quer enviar?"
	EmptyTrayAdd     = "Fotos, documentos, pastas ou um texto. Toque em Adicionar."
	EmptyTrayDrag    = "Fotos, documentos, pastas ou um texto. Arraste para cá ou escolha abaixo."
	EmptyTrayArrived = "Nada chegou ainda"
	EmptyTrayPeer    = "O que o outro dispositivo enviar aparece aqui."
	EmptyTraySend    = "Quero enviar"
)

// Actions of the trays. On a button with an icon alone, a screen reader reads
// the name of the item after the action. Saving is Save.
const (
	ActionDownload    = "Baixar"
	ActionDownloadAll = "Baixar todos"
	ActionRetry       = "Tentar de novo"
	ActionCancel      = "Cancelar"
	ActionSaveAgain   = "Salvar de novo"
	// ActionDownloadAgain is for a finished file or folder that is still offered.
	ActionDownloadAgain = "Baixar de novo"
	ActionSaveAll       = "Salvar todos"
	ActionCopy          = "Copiar"
	ActionRemove        = "Remover"
	ActionFolderBack    = "Voltar uma pasta"
	ActionShowAll       = "Mostrar tudo"
	ActionShowLess      = "Mostrar menos"

	ActionAdd       = "Adicionar"
	ActionAddFiles  = "Arquivos"
	ActionAddFolder = "Pasta"
	ActionAddText   = "Texto"
	ActionPaste     = "Colar o que copiei"
)

const (
	// TextKind stands below a text in a tray, where a file has its size.
	TextKind = "Texto"
	// SaveByTap explains why finished files are not in the downloads yet.
	SaveByTap = "Neste dispositivo, um arquivo recebido só é salvo quando você toca em Salvar."
)

// TrayTexts are the words that the script of the trays fills in, together with
// those for all scripts.
type TrayTexts struct {
	Scripts
	// Separator stands between the parts of the line below a name.
	Separator string `json:"separator"`
	// Advised is a {failed} state followed by {advice}.
	Advised string `json:"advised"`
	// FilesSize is a number of {files} with their {size}.
	FilesSize   string `json:"filesSize"`
	FilesFailed Plural `json:"filesFailed"`
	// Ready says how many files are {done}, for {n} files in total.
	Ready Plural `json:"ready"`
	// ReadySize is Ready as {ready}, with the {size} transferred so far.
	ReadySize string `json:"readySize"`
	Nothing   string `json:"nothing"`
	// OffersSize follows ActionDownloadAll where there is room.
	OffersSize string `json:"offersSize"`
	// Progress names the progress bar of an item.
	Progress string `json:"progress"`
	// Inside says in which {path} the open folder lies.
	Inside        string `json:"inside"`
	PathSeparator string `json:"pathSeparator"`
	Offered       Plural `json:"offered"`
	TextArrived   string `json:"textArrived"`
	Removed       string `json:"removed"`
	Undo          string `json:"undo"`
	Copied        string `json:"copied"`
	CopyFailed    string `json:"copyFailed"`
	// MemoryLimit says how much a window without a service worker takes at once.
	MemoryLimit string `json:"memoryLimit"`
}

// NewTrayTexts returns the words for the script of the trays.
func NewTrayTexts() TrayTexts {
	return TrayTexts{
		Scripts:       ScriptTexts(),
		Separator:     " · ",
		Advised:       "{failed}. {advice}",
		FilesSize:     "{files}, {size}",
		FilesFailed:   Plural{"{n} falhou", "{n} falharam"},
		Ready:         Plural{"{done} de {n} pronto", "{done} de {n} prontos"},
		ReadySize:     "{ready}, {size}",
		Nothing:       "Nada ainda",
		OffersSize:    " ({files}, {size})",
		Progress:      "Progresso de {name}",
		Inside:        "em {path}",
		PathSeparator: " / ",
		Offered:       Plural{"{n} arquivo oferecido", "{n} arquivos oferecidos"},
		TextArrived:   ReceivedText,
		Removed:       "Removido da lista",
		Undo:          "Desfazer",
		Copied:        TextCopied,
		CopyFailed:    "Não foi possível copiar o texto.",
		MemoryLimit: "Esta janela só recebe até {size} por vez. " +
			"Para receber mais, use uma janela normal de um navegador atualizado ou o aplicativo para computador.",
	}
}

// TrayTextsJSON is NewTrayTexts as the page hands it to the script.
func TrayTextsJSON() string {
	data, err := json.Marshal(NewTrayTexts(), json.Deterministic(true))
	if err != nil {
		panic(err) // Strings and maps of strings always encode.
	}
	return string(data)
}

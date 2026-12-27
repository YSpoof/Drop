package text

import "encoding/json/v2"

// What the page says about the desktop app that it belongs to. Its buttons and
// the notice of the fallback are in pt_desktop.go.
const (
	AppUnreachable = "O Drop não está respondendo. Tentando de novo…"
	// UpdateApp is UpdateReason in the desktop app.
	UpdateApp = "Este aplicativo e o outro lado têm versões diferentes do Drop e não se entendem. " +
		"Baixe a versão nova, abra e conecte de novo."
	DownloadDirInSession = "Para mudar a pasta, saia da sessão."
	MenuEntryTitle       = "Menu de aplicativos"
	MenuEntryAdded       = "O Drop está no menu de aplicativos."
)

// What covers the page when it has no app any more.
const (
	AppEnded          = "O Drop foi encerrado"
	AppEndedHint      = "Você já pode fechar esta página. Para usar o Drop de novo, abra o aplicativo."
	OpenElsewhere     = "O Drop está aberto em outra aba"
	OpenElsewhereHint = "Esta aba ficou parada. Continue na outra, ou recarregue esta para usar o Drop aqui."
)

// DesktopFailures are the words for what the desktop app could not do.
type DesktopFailures struct {
	// Refused says that the dropped or pasted object {name}, and with Many {n}
	// more, is no file or folder of this computer.
	Refused Plural `json:"refused"`
	// Reasons are the words for a reason, whatever the command. Commands has those
	// for a command that failed for another reason, with unknown for every other
	// command.
	Reasons  map[string]string `json:"reasons"`
	Commands map[string]string `json:"commands"`
	// DropInstead follows a file dialog that did not open.
	DropInstead string `json:"dropInstead"`
}

// NewDesktopFailures returns the words for the scripts of the desktop app.
func NewDesktopFailures() DesktopFailures {
	const (
		useButtons = "use " + ChooseFiles + " ou " + ChooseFolder + "."
		noDialog   = "Não foi possível abrir a janela de escolha."
		noFolder   = "Não foi possível abrir a pasta."
	)
	return DesktopFailures{
		Refused: Plural{
			"O Drop não encontrou {name} neste computador. Salve como arquivo e " + useButtons,
			"O Drop não encontrou {name} e mais {n} neste computador. Salve como arquivos e " + useButtons,
		},
		Reasons: map[string]string{
			"busy":   "Uma janela de escolha já está aberta.",
			"gone":   "O arquivo não está mais lá.",
			"folder": "Escolha uma pasta para downloads que possa ser usada e tente de novo.",
			"state":  CommandFailed("state"),
		},
		Commands: map[string]string{
			"unknown":          CommandFailed("unknown"),
			"host":             CommandFailed("unknown"),
			"join":             CommandFailed("unknown"),
			"pickFiles":        noDialog,
			"pickFolder":       noDialog,
			"pickDownloadDir":  noDialog,
			"resetDownloadDir": "Não foi possível mudar a pasta.",
			"dropped":          "Nem tudo foi adicionado. Tente de novo ou " + useButtons,
			"showInFolder":     noFolder,
			"openDownloads":    noFolder,
			"openLink":         "Não foi possível abrir o link.",
			"setMenuEntry":     "Não foi possível mudar o menu de aplicativos.",
		},
		DropInstead: "Você também pode soltar os arquivos na janela do Drop.",
	}
}

// DesktopFailuresJSON is NewDesktopFailures as the page hands it to the scripts.
func DesktopFailuresJSON() string {
	data, err := json.Marshal(NewDesktopFailures(), json.Deterministic(true))
	if err != nil {
		panic(err) // Strings and maps of strings always encode.
	}
	return string(data)
}

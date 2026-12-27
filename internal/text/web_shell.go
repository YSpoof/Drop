package text

import (
	"encoding/json/v2"
	"strings"
)

// Home screen. The buttons and headings that the menu of the CLI has too are
// MenuHost and MenuJoin.
const (
	HomeShow     = "Mostrar um código"
	HomeShowHint = "O outro dispositivo digita ou aponta a câmera."
	KeysLabel    = "Teclado numérico"
	KeyDelete    = "Apagar"
)

// Menu of the page, whose settings are MenuSettings.
const (
	MenuLabel   = "Menu"
	MenuStats   = "Estatísticas"
	MenuInstall = "Instalar o Drop"
	MenuAbout   = "Sobre e doações"
)

// Connecting and waiting screen, and the strip with the two devices.
const (
	ConnectingHint = "Leva só alguns segundos."
	HostAwayTitle  = "O outro dispositivo saiu por um instante"
	KeepOpen       = "Deixe esta tela aberta."
	WaitingTitle   = "Digite este código no outro dispositivo"
	WaitingHint    = "Ou aponte a câmera dele para o QR code."
	QRCodeLabel    = "QR code do link"
	CopyLink       = "Copiar link"
	CopyCode       = "Copiar código"
	NobodyCanJoin  = "Enquanto isso, ninguém consegue entrar."
	OtherDevice    = "Outro dispositivo"
	LeaveWaiting   = "Sair"
	LeaveSession   = "Sair da sessão"
	Continues      = "Tudo continua de onde parou."
	// DownloadsStopped stands in place of Continues with the browser engine,
	// whose downloads do not continue.
	DownloadsStopped = "Se um download foi interrompido, baixe de novo quando a conexão voltar."
)

// DownloadInterrupted is the message when downloads end early.
const DownloadInterrupted = "O download foi interrompido."

// Words are the words for a code of the feed. A template hands a list of them to
// the browser, because templstack translates no function that writes numbers.
type Words struct{ Code, Text string }

// ConnectFailures returns why a first connection failed, for the outcome of the
// session or, after joinFailed, its reason. {code} is the place of the code. The
// code unknown holds the words for every other one.
func ConnectFailures() []Words {
	joinFailed := func(reason string) string { return JoinFailed(reason, 0) }
	return []Words{
		{"invalid", "Não achamos o código {code}. Confira os números no outro dispositivo."},
		{"busy", joinFailed("busy") + " Tente de novo daqui a pouco."},
		{"away", joinFailed("away") + " O outro dispositivo não voltou. Peça um código novo."},
		{"state", joinFailed("state")},
		{"rateLimited", "Muitas tentativas."},
		{"unreachable", SessionEnded("unreachable") +
			" Os dois não se alcançaram diretamente. Conecte os dois à mesma rede e tente de novo."},
		{"serverUnreachable", SessionEnded("serverUnreachable") + " Verifique a internet e tente de novo."},
		{"noCode", SessionEnded("noCode")},
		{"ended", SessionEnded("ended")},
		{"lost", CodeLapsed},
		{"replaced", continuedElsewhere},
		{"updateNeeded", SessionEnded("updateNeeded")},
		{"serverUnsupported", SessionEnded("serverUnsupported")},
		{"unknown", joinFailed("unknown")},
	}
}

// GuestFailures returns why a guest did not reach the waiting host, for the
// reason of the link state.
func GuestFailures() []Words {
	return []Words{
		{"unreachable", "Um dispositivo tentou entrar e não conseguiu. " + WaitingReason("unreachable") +
			" Conecte os dois à mesma rede."},
		{"updateNeeded", UpdatePeer},
		{"left", WaitingReason("left")},
		{"unknown", WaitingReason("unknown")},
	}
}

// Countdown returns the words for the seconds until the next attempt, as
// Unfinished does, and none for no time.
func Countdown() []Words {
	return []Words{{"one", WaitSeconds(1)}, {"many", numberPlace(WaitSeconds(2), "2")}}
}

// Notice is a short message with its kind, as ui/toasts.js knows it.
type Notice struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// ShellTexts are the words that the scripts around the trays fill in.
type ShellTexts struct {
	// Notices are the messages that the page or a script shows by their name.
	Notices map[string]Notice `json:"notices"`
	// NewCode says that a waiting host got another {code}.
	NewCode string `json:"newCode"`
	// ChooseAgain says how many own files a reload took off the list.
	ChooseAgain Plural `json:"chooseAgain"`
	// FilesFailed says how many files failed one after the other.
	FilesFailed Plural `json:"filesFailed"`
	// Devices are the default names, by the kinds of ui/device.js.
	Devices map[string]string `json:"devices"`
	// KeepOpen is the hint on a phone when the first transfer of a session starts.
	KeepOpen Offer `json:"keepOpen"`
	// NotifyOffer offers a notification at the end of the transfers.
	NotifyOffer Offer `json:"notifyOffer"`
	// Finished is the notification itself.
	Finished Finished `json:"finished"`
}

// Offer is a message with the label of its action.
type Offer struct {
	Text  string `json:"text"`
	Label string `json:"label"`
}

// Finished are the words of the notification at the end of the transfers. Those
// for the numbers that are not 0 follow each other. It can appear on a locked
// screen, so it names no file, no text, no device and no code.
type Finished struct {
	Title     string `json:"title"`
	Received  Plural `json:"received"`
	Delivered Plural `json:"delivered"`
	Failed    Plural `json:"failed"`
}

var filesFailed = Plural{"{n} arquivo falhou.", "{n} arquivos falharam."}

// NewShellTexts returns the words for the scripts around the trays.
func NewShellTexts() ShellTexts {
	return ShellTexts{
		Notices: map[string]Notice{
			"linkCopied":          {"success", LinkCopied},
			"linkNotCopied":       {"error", "Não foi possível copiar o link."},
			"codeCopied":          {"success", CodeCopied},
			"codeNotCopied":       {"error", "Não foi possível copiar o código."},
			"shareFailed":         {"error", "Os arquivos compartilhados não chegaram. Compartilhe de novo."},
			"textNotSent":         {"error", "O texto não foi enviado. Tente de novo."},
			"downloadInterrupted": {"error", DownloadInterrupted},
			"pixCopied":           {"success", PixKeyCopied},
			"pixNotCopied":        {"error", "Não foi possível copiar a chave PIX. Selecione a chave e copie."},
			"settingsSaved":       {"success", "Configurações salvas"},
			"statsReset":          {"success", StatsReset},
			"notifyOn":            {"success", "O Drop avisa quando as transferências terminarem."},
			"notifyBlocked":       {"error", NotifyBlocked},
			"developerOn":         {"info", "Modo de desenvolvedor ativado"},
			"developerOff":        {"info", "Modo de desenvolvedor desativado"},
		},
		NewCode: "O código mudou. O novo é {code}.",
		ChooseAgain: Plural{
			"{n} arquivo precisa ser escolhido de novo.",
			"{n} arquivos precisam ser escolhidos de novo.",
		},
		FilesFailed: filesFailed,
		Devices: map[string]string{
			"androidPhone":  "Celular Android",
			"androidTablet": "Tablet Android",
			"iPhone":        "iPhone",
			"iPad":          "iPad",
			"windows":       "Computador Windows",
			"mac":           "Computador Mac",
			"linux":         "Computador Linux",
			"chromebook":    "Chromebook",
			"other":         "Navegador",
		},
		KeepOpen:    Offer{"Deixe esta tela aberta até terminar. O celular pode parar o Drop em segundo plano.", "Entendi"},
		NotifyOffer: Offer{"Quer um aviso quando as transferências terminarem?", "Ativar"},
		Finished: Finished{
			Title:     "As transferências terminaram",
			Received:  Plural{"{n} arquivo recebido.", "{n} arquivos recebidos."},
			Delivered: Plural{"{n} arquivo entregue.", "{n} arquivos entregues."},
			Failed:    filesFailed,
		},
	}
}

// ShellTextsJSON is NewShellTexts as the page hands it to the scripts.
func ShellTextsJSON() string {
	data, err := json.Marshal(NewShellTexts(), json.Deterministic(true))
	if err != nil {
		panic(err) // Strings and maps of strings always encode.
	}
	return string(data)
}

// WordsFor returns the words for a code, those for unknown when the list does
// not have it, and nothing without a code. It also runs in the browser.
func WordsFor(words []Words, code string) string {
	unknown := ""
	for _, each := range words {
		if each.Code == code {
			return each.Text
		}
		if each.Code == "unknown" {
			unknown = each.Text
		}
	}
	if code == "" {
		return ""
	}
	return unknown
}

// FillWords puts value in the place of the words, such as {code}. It also runs in
// the browser.
func FillWords(words, place, value string) string { return strings.ReplaceAll(words, place, value) }

package text

import "strings"

// Advice is what the web app says after the shared reason of a failure the user
// can do something about, and empty for every other reason. The advice for
// changed fits only an own item. share is the reason of a refused save.
func Advice(reason string) string {
	switch reason {
	case "space":
		return "Libere espaço e tente de novo."
	case "changed":
		return "Adicione o arquivo de novo."
	case "inUse":
		return "Feche o outro programa que recebe o arquivo."
	case "share":
		return "Receba o arquivo no navegador Safari."
	default:
		return ""
	}
}

// OfferedNote is what the web app says below a file that is offered again
// after its download ended early, for the reason of receivedState, and empty
// without such a reason.
func OfferedNote(reason string) string {
	switch reason {
	case "interrupted":
		return "O download foi interrompido. Se um arquivo ficou na pasta de downloads, ele está incompleto, " +
			"mesmo que o navegador mostre que terminou."
	case "refused":
		return "O navegador não começou o download. Permita vários downloads neste site."
	default:
		return ""
	}
}

// DoneNote is OfferedNote below a finished file, whose second download ended
// early.
func DoneNote(reason string) string {
	switch reason {
	case "interrupted":
		return "O novo download não terminou. Se ele deixou um arquivo na pasta de downloads, " +
			"esse arquivo está incompleto. O do download anterior está completo."
	default:
		return OfferedNote(reason)
	}
}

// CommandFailed is why the web app could not do what was asked, for the reason
// of commandFailed.
func CommandFailed(reason string) string {
	switch reason {
	case "state":
		return "Isso não é possível agora."
	case "text":
		return "O texto está vazio ou é longo demais. Um texto longo pode ser enviado como arquivo."
	case "unsupported":
		return cannotRun
	case "share":
		return "Este dispositivo não aceita compartilhar este arquivo."
	case "fileLimit":
		return "Este arquivo é grande demais para esta janela. " +
			"Use uma janela normal de um navegador atualizado ou o aplicativo para computador."
	case "zipLimit":
		return "Estes arquivos juntos são grandes demais para esta janela. Baixe menos de cada vez, " +
			"ou use uma janela normal de um navegador atualizado ou o aplicativo para computador."
	case "invalid":
		return "O Drop não reconheceu o pedido."
	default:
		return "Não foi possível concluir a ação."
	}
}

// BrowserMissing says what helps, for an entry of missing in browserInfo.
func BrowserMissing(code string) string {
	switch code {
	case "secureContext":
		return "O Drop precisa de um endereço seguro, que comece com https://."
	case "webRtc":
		return "Este navegador não permite a conexão direta entre dispositivos. Use outro navegador."
	case "language":
		return "Este navegador é antigo demais. Atualize o navegador ou use outro."
	case "storage":
		return "O navegador não deixou o Drop guardar os arquivos recebidos. Recarregue a página ou use outro navegador."
	default:
		return cannotRun
	}
}

const cannotRun = "Este navegador ou endereço não pode usar o Drop."

// Plural holds the words for a number of things. {n} is the place of the number.
type Plural struct {
	One  string `json:"one"`
	Many string `json:"many"`
}

// Scripts are the words that the scripts of the web app fill in themselves.
// A place such as {done} is where a script puts a value. Each map goes from the
// code of a feed event to its words; where a code can be one the program does
// not know, the key unknown holds the words for it.
type Scripts struct {
	SizeProgress string `json:"sizeProgress"`
	// Failed is the state of a failed item with its {reason}.
	Failed string `json:"failed"`
	Files  Plural `json:"files"`
	Items  Plural `json:"items"`
	// Fail holds the reasons of a failed item, with sessionEnded of the feed and
	// noLongerOffered of the interface.
	Fail map[string]string `json:"fail"`
	// Advice has no unknown: a reason without an entry has no advice.
	Advice map[string]string `json:"advice"`
	// Note holds what a row says below an offered file whose download ended
	// early, and NoteDone the same below a finished one. Neither has unknown.
	Note     map[string]string `json:"note"`
	NoteDone map[string]string `json:"noteDone"`
	Sent     map[string]string `json:"sent"`
	Download map[string]string `json:"download"`
	// Command holds the reasons of commandFailed.
	Command map[string]string `json:"command"`
	Missing map[string]string `json:"missing"`
	// Added holds the problems with an added file or folder at {path}.
	Added map[string]string `json:"added"`
}

// ScriptTexts returns the words for the scripts.
func ScriptTexts() Scripts {
	fail := words(FailReason,
		"read", "changed", "write", "space", "size", "name", "inUse", "protocol", "sessionEnded")
	fail["noLongerOffered"] = NoLongerOffered

	advice := map[string]string{}
	for _, reason := range []string{"space", "changed", "inUse", "share"} {
		advice[reason] = Advice(reason)
	}

	note, noteDone := map[string]string{}, map[string]string{}
	for _, reason := range []string{"interrupted", "refused"} {
		note[reason], noteDone[reason] = OfferedNote(reason), DoneNote(reason)
	}

	added := func(reason string) string { return AddedProblem(reason, "{path}") }
	return Scripts{
		SizeProgress: strings.NewReplacer(Size(0), "{done}", Size(1), "{total}").Replace(SizeProgress(0, 1)),
		Failed:       Failed("{reason}"),
		Files:        Plural{numberPlace(Files(1), "1"), numberPlace(Files(2), "2")},
		Items:        Plural{numberPlace(Items(1), "1"), numberPlace(Items(2), "2")},
		Fail:         fail,
		Advice:       advice,
		Note:         note,
		NoteDone:     noteDone,
		Sent: words(SentState,
			"offered", "queued", "sending", "sent", "delivered", "declined", "failed"),
		Download: words(DownloadState,
			"available", "pulled", "receiving", "interrupted", "done", "failed", "dismissed"),
		Command: words(CommandFailed, "state", "text", "unsupported", "share", "fileLimit", "zipLimit", "invalid"),
		Missing: words(BrowserMissing, "secureContext", "webRtc", "language", "storage"),
		Added:   words(added, "read", "name", "watch", "duplicate"),
	}
}

// words maps each code, and unknown, to its sentence.
func words(sentence func(string) string, codes ...string) map[string]string {
	byCode := map[string]string{"unknown": sentence("unknown")}
	for _, code := range codes {
		byCode[code] = sentence(code)
	}
	return byCode
}

// numberPlace puts {n} where counted, the words for a number, has that number.
func numberPlace(counted, number string) string {
	return strings.Replace(counted, number, "{n}", 1)
}

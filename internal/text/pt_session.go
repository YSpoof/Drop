package text

// Code entry.
const (
	CodePrompt    = "Digite o código da sessão (4 dígitos)"
	ErrCodeDigits = "O código deve ter exatamente 4 dígitos."
	CodeEntryKeys = "enter entrar  esc voltar  ctrl+c fechar"
)

// Waiting screen, header and copy results.
const (
	RequestingCode = "Gerando o código…"
	WaitingPeer    = "Aguardando o outro dispositivo…"
	ServerLost     = "Sem conexão com o servidor. Reconectando…"
	CodeCopied     = "Código copiado"
	LinkCopied     = "Link copiado"
	TextCopied     = "Texto copiado"
	NoClipboard    = "Nenhuma ferramenta de área de transferência encontrada."
	WaitingKeys    = "c copiar código  C copiar link  esc/q voltar  ctrl+c fechar"
)

// CodeLabel shows the code of a host.
func CodeLabel(code string) string { return "Código: " + code }

// LinkLabel shows the share link of a host.
func LinkLabel(link string) string { return "Link: " + link }

// PeerLabel names the other device in the header. The name has to be cleaned.
func PeerLabel(name string) string { return "Dispositivo: " + name }

// CopyCodeFailed reports that the code was not copied.
func CopyCodeFailed(detail string) string { return "Falha ao copiar o código: " + detail }

// CopyLinkFailed reports that the share link was not copied.
func CopyLinkFailed(detail string) string { return "Falha ao copiar o link: " + detail }

// CopyTextFailed reports that a received text was not copied.
func CopyTextFailed(detail string) string { return "Falha ao copiar o texto: " + detail }

// Confirmation before a session is left or the program ends.
const (
	ConfirmLeaveTitle = "Sair da sessão?"
	ConfirmExitTitle  = "Fechar o Drop?"
)

// ConfirmStops says how many transfers stop when the user confirms.
func ConfirmStops(n int) string {
	if n == 0 {
		return "Nenhuma transferência em andamento."
	}
	return plural(n, "transferência será interrompida.", "transferências serão interrompidas.")
}

// ConfirmKeys names the key that confirms, which is the one that opened the
// confirmation.
func ConfirmKeys(key string) string {
	return "Pressione " + key + " novamente para confirmar, esc para continuar"
}

// Reconnection, the end of a session and versions.
const (
	ConnectionLost     = "Conexão perdida. Reconectando…"
	ConnectionRestored = "Conexão restabelecida."
	UpdatePeer         = "O outro dispositivo precisa atualizar o Drop."
)

// UpdateThis says that this device has to be updated because its peer speaks a
// newer version. The link is left out when it is empty.
func UpdateThis(link string) string {
	return withLink("Este dispositivo precisa atualizar o Drop.", link)
}

// Unsupported says that the server no longer accepts this client.
func Unsupported(link string) string {
	return withLink("Esta versão do Drop não é mais aceita pelo servidor. Atualize o Drop.", link)
}

// UpdateAvailable is the notice of a newer client release.
func UpdateAvailable(link string) string {
	return withLink("Há uma versão nova do Drop.", link)
}

func withLink(sentence, link string) string {
	if link == "" {
		return sentence
	}
	return sentence + " Baixe em " + link
}

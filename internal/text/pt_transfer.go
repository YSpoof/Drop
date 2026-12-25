package text

import "strconv"

// Lists of the transfer screen.
const (
	ListOffers    = "Para baixar"
	ListDownloads = "Downloads"
	ListSent      = "Envios"

	EmptyOffers    = "Aguardando ofertas do outro dispositivo"
	EmptyDownloads = "Nenhum download ainda"
	EmptySent      = "Nada enviado. Pressione e para enviar."

	NothingSelected = "Nada selecionado"
	NoResults       = "Nenhum resultado"
	NoLongerOffered = "o outro dispositivo não oferece mais o arquivo"
	AddPrompt       = "Arquivo ou pasta para enviar:"
	ErrNoPath       = "Este caminho não existe."
	ReceivedText    = "Texto recebido"
	// TerminalTooSmall names the smallest terminal the screen fits in.
	TerminalTooSmall = "Aumente o terminal para pelo menos 40×12"
)

// Key hints of the transfer screen. Those of the focused list come first, then
// ListKeys, CopyKeys while this device hosts, and LeaveKeys. In 40 columns they
// take four lines at most, which leaves room for the lists in 12 rows.
const (
	OffersKeys = "↑/↓ mover  enter abrir  esc voltar  espaço marcar  a todos  d baixar  " +
		"r remover  f buscar"
	DownloadsKeys = "↑/↓ mover  enter abrir texto  x cancelar  d tentar de novo"
	SentKeys      = "↑/↓ mover  enter abrir  esc voltar  x/r retirar"
	ListKeys      = "e enviar  tab lista"
	CopyKeys      = "c código  C link"
	LeaveKeys     = "q sair  ctrl+c fechar"
	// EndedKeys come before LeaveKeys once the session is over.
	EndedKeys  = "↑/↓ mover  enter abrir  esc voltar  tab lista"
	SearchKeys = "digite para filtrar  ↑/↓ resultados  enter confirmar  esc cancelar"
	PathKeys   = "tab completar  enter enviar  esc cancelar"
	ReaderKeys = "↑/↓ rolar  pgup/pgdn página  c copiar  esc voltar"
)

// SearchPrompt shows the query of the search.
func SearchPrompt(query string) string { return "Buscar: " + query }

// ErrPath reports a typed path that could not be examined.
func ErrPath(detail string) string { return "Não foi possível abrir este caminho: " + detail }

// TextItem is the row of a received text, by its first line.
func TextItem(firstLine string) string { return "Texto: " + firstLine }

// ScrollPosition shows which rows of a list are visible.
func ScrollPosition(from, to, total int) string {
	return strconv.Itoa(from) + "–" + strconv.Itoa(to) + " / " + strconv.Itoa(total)
}

// Lines of quick mode. Names and paths have to be cleaned.
const (
	PressCopy = "Pressione c para copiar o código, C para copiar o link"
	PressQuit = "Pressione Ctrl+C novamente para sair, outra tecla para continuar"
)

// PeerConnected names the device that connected.
func PeerConnected(name string) string { return "Conectado a " + name }

// Sending announces the start of an upload.
func Sending(name string) string { return "Enviando: " + name }

// Delivered reports a file the peer confirmed.
func Delivered(name string) string { return "Entregue: " + name }

// Declined reports a file the peer removed without downloading it.
func Declined(name string) string { return "Recusado: " + name }

// SendFailed reports a file that was not delivered. The reason is the result of
// FailReason.
func SendFailed(name, reason string) string {
	return "Falha ao enviar " + name + ": " + reason
}

// Received reports a downloaded file by the name it was saved as.
func Received(savedAs string, size int64) string {
	return "Recebido: " + savedAs + " (" + Size(size) + ")"
}

// DownloadFailed reports a failed download. The reason is the result of
// FailReason or NoLongerOffered.
func DownloadFailed(name, reason string) string {
	return "Falha ao baixar " + name + ": " + reason
}

// TextFrom heads a received text that is printed below it.
func TextFrom(name string) string { return "Texto de " + name + ":" }

// Watching says that a folder is watched for new files.
func Watching(dir string) string { return "Observando a pasta " + dir }

// NotDelivered sums up the command-line files that did not arrive.
func NotDelivered(n int) string {
	return plural(n, "arquivo não foi entregue", "arquivos não foram entregues")
}

// DownloadsFailed sums up the downloads that did not arrive.
func DownloadsFailed(n int) string {
	return plural(n, "download falhou", "downloads falharam")
}

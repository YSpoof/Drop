package text

// Titles of the dialogs of the desktop app, and the buttons that open them. A
// message box has AppName as its title.
const (
	ChooseFiles       = "Escolher arquivos"
	ChooseFolder      = "Escolher pasta"
	ChooseDownloadDir = "Escolher a pasta para downloads"
)

// Errors that end the desktop app, or keep it from starting. ErrServerURL is
// one of them too.
const (
	ErrNoBrowser = "Não foi possível abrir a janela do Drop. " +
		"Instale o Google Chrome, o Chromium ou o Microsoft Edge e abra o Drop de novo."
	ErrPageNotOpened = "O Drop não abriu no navegador. " +
		"Instale o Google Chrome, o Chromium ou o Microsoft Edge e abra o Drop de novo."
	ErrWindowLost     = "A janela do Drop parou de funcionar e não pôde ser aberta de novo. Abra o Drop novamente."
	ErrPageCrashed    = "A página do Drop falhou várias vezes seguidas. Abra o Drop novamente."
	ErrStopped        = "O Drop parou por causa de uma falha interna. Abra o Drop novamente."
	ErrAlreadyRunning = "O Drop já está aberto e não responde. " +
		"Feche o que está aberto ou reinicie o computador, e abra o Drop de novo."
)

// ErrDesktopStart reports any other failure that keeps the app from starting.
func ErrDesktopStart(detail string) string {
	return "Não foi possível iniciar o Drop. Reinicie o computador e tente de novo. Detalhe: " + detail
}

// The notice of the page in the default browser, and the button that ends the
// app there.
const (
	FallbackNotice = "O Drop funciona melhor no Chrome, no Chromium ou no Edge. Mantenha esta aba aberta."
	QuitDrop       = "Sair do Drop"
)

// What only the desktop app shows about files, folders and itself. The field of
// the download folder is DownloadDir.
const (
	OpenDownloads      = "Abrir pasta de downloads"
	ResetDownloadDir   = "Usar a pasta Downloads"
	ShowInFolder       = "Mostrar na pasta"
	WatchedFolder      = "Acompanhando"
	DownloadNewVersion = "Baixar a versão nova"
)

// DownloadDirUnusable says that no session can start with this download folder.
func DownloadDirUnusable(dir string) string {
	return "Não é possível usar a pasta de downloads " + dir + ". Conecte o disco ou escolha outra pasta."
}

// The entry in the applications menu, whose name is AppName, and the settings
// that add and remove it.
const (
	MenuEntryComment = "Envie arquivos e textos entre dispositivos"
	AddToMenu        = "Adicionar ao menu"
	RemoveFromMenu   = "Remover do menu"
)

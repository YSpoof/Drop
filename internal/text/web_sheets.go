package text

// Settings and first run. The sheet has the title MenuSettings, and the field
// for the name the label DisplayName.
const (
	NameHint            = "É assim que os outros dispositivos veem você."
	AutoDownload        = "Baixar tudo automaticamente"
	AutoDownloadHint    = "Os arquivos chegam sem perguntar, assim que são oferecidos."
	ChooseDownloads     = "Eu escolho o que baixar"
	ChooseDownloadsHint = "Você vê a lista primeiro."
	NotifyEnd           = "Avisar quando terminar"
	NotifyEndHint       = "Uma notificação aparece quando as transferências terminam e o Drop está em segundo plano."
	NotifyBlocked       = "O navegador bloqueia as notificações do Drop. Libere as notificações nas permissões deste site e ative de novo."

	SetupTitle = "Antes de começar"
	SetupStep1 = "Passo 1 de 2"
	SetupStep2 = "Passo 2 de 2"
	SetupName  = "Como este dispositivo se chama?"
	SetupMode  = "Quando oferecerem arquivos a você"
	SetupNext  = "Continuar"
	SetupBack  = "Voltar"
	SetupStart = "Começar"
)

// Statistics, whose sheet has the title MenuStats and the button ResetStats.
const (
	StatsSentLabel     = "Enviados"
	StatsReceivedLabel = "Recebidos"
	StatsHint          = "Contados só neste dispositivo, desde o primeiro uso."
	StatsConfirm       = "Zerar mesmo?"
)

// StatsFiles returns the words for a number of files: none, one, and many with
// the place {n}.
func StatsFiles() []Words {
	return []Words{{"none", "Nenhum arquivo"}, {"one", Files(1)}, {"many", numberPlace(Files(2), "2")}}
}

// About. The reminder is DonationTitle and DonationBody.
const (
	AboutTitle   = "Sobre o Drop"
	AboutBody    = "O Drop passa os arquivos direto de um dispositivo para o outro. Nada fica guardado no caminho."
	AboutContact = "Achou um problema? Escreva para"
	// ContactAddress is the mail address of the project.
	ContactAddress = "contato@lzart.com.br"
	VersionLabel   = "Versão"
)

// Install sheet, whose title is MenuInstall.
const (
	InstallHere      = "Neste dispositivo"
	InstallHereHint  = "O Drop abre em uma janela própria, como um aplicativo."
	InstallNow       = "Instalar"
	InstallIosShare  = "Toque no botão Compartilhar do navegador."
	InstallIosAdd    = "Escolha Adicionar à Tela de Início."
	InstallMenu      = "Abra o menu do navegador e escolha a opção de instalar o Drop ou de adicionar à tela inicial."
	InstallApp       = "Aplicativo para computador"
	InstallAppHint   = "Uma janela própria, que salva direto na sua pasta."
	InstallCLI       = "Linha de comando"
	InstallCLIHint   = "Para usar o Drop no terminal."
	InstallWindows   = "Windows"
	InstallLinux     = "Linux"
	InstallNothing   = "Este navegador não instala o Drop. Ele funciona normalmente aqui na página."
	InstallInstalled = "O Drop já está instalado neste dispositivo."
)

// DeveloperMode names the sign beside the logo while the mode is on.
const DeveloperMode = "Modo de desenvolvedor"

package text

// Settings screen.
const (
	DisplayName       = "Nome de exibição"
	DisplayNameEmpty  = "vazio: usa o nome do computador"
	DownloadDir       = "Pasta para downloads"
	DownloadDirEmpty  = "vazio: usa a pasta Downloads"
	Save              = "Salvar"
	TransferStats     = "Estatísticas de transferência"
	ResetStats        = "Zerar estatísticas"
	ResetStatsConfirm = "Pressione enter novamente para zerar, esc para cancelar"
	StatsReset        = "Estatísticas zeradas"
	ErrNotFolder      = "Este caminho não é uma pasta."
	ErrNoFolder       = "Esta pasta não existe."
	SettingsKeys      = "↑/↓ mover  enter confirmar  tab completar  esc voltar sem salvar"
)

// StatsSent is the total of the files sent.
func StatsSent(files, bytes int64) string {
	return "Enviados: " + Files(files) + ", " + Size(bytes)
}

// StatsReceived is the total of the files received.
func StatsReceived(files, bytes int64) string {
	return "Recebidos: " + Files(files) + ", " + Size(bytes)
}

// SaveFailed reports that the settings were not saved.
func SaveFailed(detail string) string { return "Falha ao salvar as configurações: " + detail }

// Donation reminder and the PIX key in the settings.
const (
	// PixKey is the random PIX key of the project.
	PixKey        = "cee3846a-a1ab-4e81-83ac-c5edb016fd71"
	DonationTitle = "Gostou do Drop?"
	DonationBody  = "O Drop é gratuito. Um PIX ajuda a manter o projeto."
	PixKeyLabel   = "Chave PIX"
	CopyPixKey    = "Copiar chave PIX"
	PixKeyCopied  = "Chave PIX copiada"
	Close         = "Fechar"
	DonationKeys  = "←/→ mover  enter confirmar"
)

// CopyPixFailed reports that the PIX key was not copied.
func CopyPixFailed(detail string) string { return "Falha ao copiar a chave PIX: " + detail }

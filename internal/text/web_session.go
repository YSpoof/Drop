package text

// The question before a session with unfinished transfers is left, whose title
// is ConfirmLeaveTitle.
const (
	LeaveKeeps = "Os arquivos que já chegaram continuam com você."
	LeaveStay  = "Continuar na sessão"
)

// The sheet for two sides with different versions.
const (
	UpdateTitle  = "Atualize para continuar"
	UpdateReason = "Esta página e o outro lado têm versões diferentes do Drop e não se entendem. " +
		"Atualize a página e conecte de novo."
	UpdateOther = "Se este aviso voltar, atualize o Drop no outro dispositivo também."
	UpdateNow   = "Atualizar agora"
)

// Unfinished returns the words for the files that leaving now would stop: none,
// one, and many with the place {n}.
func Unfinished() []Words {
	return []Words{
		{"none", ConfirmStops(0)},
		{"one", "1 arquivo ainda não terminou."},
		{"many", "{n} arquivos ainda não terminaram."},
	}
}

// SessionEndings returns why a session is over whose lists stay on the screen, as
// ConnectFailures does for the home screen.
func SessionEndings() []Words {
	return []Words{
		{"ended", SessionEnded("ended")},
		// The shared words say that there is no way back, and here a guest has one.
		{"lost", "A conexão com o outro dispositivo foi perdida."},
		{"replaced", continuedElsewhere},
		{"invalid", "O código {code} não existe mais."},
		{"busy", JoinFailed("busy", 0)},
		{"away", JoinFailed("away", 0)},
		{"state", JoinFailed("state", 0)},
		{"rateLimited", "Muitas tentativas."},
		{"unreachable", SessionEnded("unreachable")},
		{"serverUnreachable", SessionEnded("serverUnreachable") + " Verifique a internet."},
		{"noCode", SessionEnded("noCode")},
		{"updateNeeded", SessionEnded("updateNeeded")},
		{"serverUnsupported", SessionEnded("serverUnsupported")},
		{"unknown", SessionEnded("unknown")},
	}
}

const continuedElsewhere = "A sessão continua em outra aba do navegador."

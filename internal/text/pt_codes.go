package text

// Each function of this file maps the codes of one family, which the engine,
// the session or the server report, to the words shown to the user.

// FailReason is why a transfer failed, for the reason of a fail message.
func FailReason(code string) string {
	switch code {
	case "read":
		return "não foi possível ler o arquivo"
	case "changed":
		return "o arquivo mudou durante o envio"
	case "write":
		return "não foi possível gravar o arquivo"
	case "space":
		return "não há espaço suficiente no disco"
	case "size":
		return "o tamanho recebido não confere"
	case "name":
		return "o nome do arquivo não é aceito"
	case "inUse":
		return "o arquivo está em uso por outro Drop"
	case "protocol":
		return "erro de comunicação entre os dispositivos"
	case "sessionEnded":
		return "a sessão terminou antes do fim"
	default:
		return "erro desconhecido"
	}
}

// JoinFailed is why a join failed, for the reason of joinFailed. The seconds
// of retryAfter are used only with the reason rateLimited.
func JoinFailed(reason string, retryAfter int) string {
	switch reason {
	case "invalid":
		return "O código não é válido."
	case "away":
		return "Quem gerou o código ficou desconectado por tempo demais."
	case "busy":
		return "Quem gerou o código já está conectado a outro dispositivo."
	case "state":
		return "Este dispositivo já está em outra sessão."
	case "rateLimited":
		return "Muitas tentativas. " + WaitSeconds(retryAfter)
	default:
		return "Não foi possível entrar na sessão."
	}
}

// WaitSeconds asks the user to wait before the next attempt.
func WaitSeconds(seconds int) string {
	if seconds < 1 {
		return "Aguarde um momento."
	}
	return "Aguarde " + plural(seconds, "segundo.", "segundos.")
}

// CodeLapsed is why a session ended as lost on which no link was ever open: the
// code no longer leads to the host.
const CodeLapsed = "O código deixou de valer antes de os dispositivos se conectarem. Peça um código novo."

// SessionEnded is the text for the outcome of a session. For joinFailed,
// updateNeeded and serverUnsupported, JoinFailed, UpdateThis or UpdatePeer, and
// Unsupported say more.
func SessionEnded(outcome string) string {
	switch outcome {
	case "ended":
		return "O outro dispositivo encerrou a sessão."
	case "lost":
		return "A conexão foi perdida e não é possível voltar à sessão."
	case "unreachable":
		return "Não foi possível estabelecer a conexão com o outro dispositivo."
	case "updateNeeded":
		return "Os dispositivos usam versões incompatíveis do Drop."
	case "replaced":
		return "Outra cópia do Drop assumiu o lugar desta no servidor."
	case "joinFailed":
		return JoinFailed("", 0)
	case "serverUnreachable":
		return "Não foi possível conectar ao servidor."
	case "serverUnsupported":
		return Unsupported("")
	case "noCode":
		return "Nenhum código está livre agora. Tente novamente mais tarde."
	default:
		return "A sessão foi encerrada."
	}
}

// LinkState is the connection state shown in the header. Besides the states of
// the session it knows ended, for a session that is over.
func LinkState(state string) string {
	switch state {
	case "connecting":
		return "Conectando…"
	case "connected":
		return "Conectado"
	case "reconnecting":
		return "Reconectando…"
	case "waiting":
		return WaitingPeer
	case "ended":
		return "Sessão encerrada"
	default:
		return "Estado desconhecido"
	}
}

// WaitingReason is why a host went back to waiting. For updateNeeded,
// UpdateThis and UpdatePeer say which device has to be updated.
func WaitingReason(reason string) string {
	switch reason {
	case "unreachable":
		return "A conexão com o outro dispositivo falhou."
	case "updateNeeded":
		return SessionEnded("updateNeeded")
	case "left":
		return "O outro dispositivo saiu."
	case "away":
		return HostAway
	default:
		return "A conexão foi encerrada."
	}
}

// SentState is the state of an own item.
func SentState(state string) string {
	switch state {
	case "offered":
		return "esperando o outro dispositivo"
	case "queued":
		return "na fila"
	case "sending", "sent":
		return "enviando"
	case "delivered":
		return "entregue"
	case "declined":
		return "recusado"
	case "failed":
		return stateFailed
	default:
		return stateUnknown
	}
}

// DownloadState is the state of a received item.
func DownloadState(state string) string {
	switch state {
	case "available":
		return "disponível"
	case "pulled":
		return "na fila"
	case "receiving":
		return "baixando"
	case "interrupted":
		return "esperando quem envia voltar"
	case "done":
		return "concluído"
	case "failed":
		return stateFailed
	case "dismissed":
		return "removido"
	default:
		return stateUnknown
	}
}

const (
	stateFailed  = "falhou"
	stateUnknown = "estado desconhecido"
)

// Failed is the state of a failed item with its reason, which is the result of
// FailReason or NoLongerOffered.
func Failed(reason string) string {
	return stateFailed + ": " + reason
}

// AddedProblem names a path of an added file or folder and what is wrong with
// it, for the reason of the engine.
func AddedProblem(reason, path string) string {
	switch reason {
	case "read":
		return "Não foi possível ler " + path
	case "watch":
		return "A pasta será verificada a cada 2 segundos: " + path
	case "name":
		return "Nome longo demais, não será enviado: " + path
	case "duplicate":
		return "Esta pasta já foi adicionada: " + path
	default:
		return "Problema com " + path
	}
}

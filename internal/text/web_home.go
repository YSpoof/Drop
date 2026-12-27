package text

// What the home screen says about items without a session.
const (
	Discard        = "Descartar"
	DiscardConfirm = "Descartar?"
)

// FilesToSend returns the words for files that wait for a device, one, and many
// with the place {n}.
func FilesToSend() []Words {
	return []Words{{"one", "1 arquivo pronto para enviar."}, {"many", "{n} arquivos prontos para enviar."}}
}

// ItemsToSend is FilesToSend when texts are among them.
func ItemsToSend() []Words {
	return []Words{{"one", "1 item pronto para enviar."}, {"many", "{n} itens prontos para enviar."}}
}

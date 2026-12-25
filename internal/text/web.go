package text

import "net/http"

// WebDescription says what Drop is, in link previews and in the web manifest.
const WebDescription = "Compartilhe arquivos e textos direto entre dispositivos, na rede local ou pela internet."

// WebHome is the link of the error page.
const WebHome = "Ir para o início"

// WebProblem is the title of the page that answers with an HTTP error status.
func WebProblem(status int) string {
	switch status {
	case http.StatusNotFound:
		return "Página não encontrada"
	default:
		return "Algo deu errado"
	}
}

// WebProblemHint says more below WebProblem.
func WebProblemHint(status int) string {
	switch status {
	case http.StatusNotFound:
		return "Este endereço não existe no Drop."
	default:
		return "Não foi possível mostrar esta página. Tente de novo em instantes."
	}
}

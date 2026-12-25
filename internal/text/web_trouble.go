package text

// CannotRunTitle heads what a browser lacks to run Drop.
const CannotRunTitle = cannotRun

// NeedsScripts stands on the page while scripts are turned off.
const NeedsScripts = "O Drop precisa de JavaScript. Ative o JavaScript nas configurações do navegador e recarregue a página."

// The page says these when its scripts have not started after some time.
const (
	NotStartedTitle = "O Drop não abriu neste navegador."
	NotStarted      = "Verifique a internet e recarregue a página. Se isso se repetir, atualize o navegador ou use outro."
)

// MissingParts returns what helps, for the entries of missing in browserInfo.
func MissingParts() []Words {
	parts := []Words{}
	for _, code := range []string{"secureContext", "webRtc", "language", "storage", "unknown"} {
		parts = append(parts, Words{code, BrowserMissing(code)})
	}
	return parts
}

package text

import "strconv"

// Usage is printed by --help, and after an argument error.
const Usage = `Uso do Drop:
  drop [opções] [caminhos…]

Modo interativo:
  drop [--host | --code <código>] [--out <pasta>] [caminhos…]

Modo rápido (imprime linhas, sem telas):
  drop --quick --host [--out <pasta>] [caminhos…]
  drop --quick --code <código> [--out <pasta>] [caminhos…]

Opções:
  --quick          Usar o modo rápido
  --host           Gerar um código e esperar o outro dispositivo
  --code <código>  Entrar em uma sessão com um código de 4 dígitos
  --out <pasta>    Salvar os arquivos recebidos nesta pasta, só nesta execução,
                   no lugar da pasta configurada ou da pasta Downloads
  --help           Mostrar esta ajuda
  --version        Mostrar a versão

Tudo depois de -- é caminho.
Para o modo rápido em segundo plano, use < /dev/null.`

// Errors of the arguments and of the start.
const (
	ErrHostAndCode   = "não é possível usar --host e --code ao mesmo tempo"
	ErrQuickNeedRole = "o modo rápido requer --host ou --code"
	ErrInvalidCode   = "código inválido: o código deve ter exatamente 4 dígitos"
	ErrNotATerminal  = "o modo interativo requer um terminal; use --quick"
	ErrNoDownloadDir = "não foi possível descobrir a pasta de downloads; use --out"
	// DetailPermission is the detail of a file operation that was refused.
	DetailPermission = "permissão negada"
)

// Version is the line of --version.
func Version(build string) string { return AppName + " " + build }

// ClientRelease follows Version on the line of --version.
func ClientRelease(number int) string {
	return "(versão do cliente " + strconv.Itoa(number) + ")"
}

// ErrRepeatedFlag reports a flag that was given twice.
func ErrRepeatedFlag(flag string) string { return "opção repetida: " + flag }

// ErrArgument reports an argument that is not accepted.
func ErrArgument(arg string) string { return "argumento inválido: " + arg }

// ErrMissingValue reports a flag without its value.
func ErrMissingValue(flag string) string { return "falta o valor de " + flag }

// ErrPathMissing reports a command-line path that does not exist.
func ErrPathMissing(path string) string { return "o caminho não existe: " + path }

// ErrPathKind reports a path that is neither a regular file nor a folder.
func ErrPathKind(path string) string {
	return "o caminho não é um arquivo nem uma pasta: " + path
}

// ErrPathAccess reports a path that could not be examined.
func ErrPathAccess(path, detail string) string {
	return "não foi possível acessar " + path + ": " + detail
}

// ErrServerURL reports an address in DROP_WS_URL that cannot be used.
func ErrServerURL(value string) string {
	return "endereço inválido em DROP_WS_URL: " + value + " (use ws:// ou wss://)"
}

// ErrDownloadDir reports a download folder that cannot be created or written.
func ErrDownloadDir(dir, detail string) string {
	return "não foi possível usar a pasta de downloads " + dir + ": " + detail
}

// ErrInternal reports a failure of the program itself.
func ErrInternal(detail string) string { return "falha interna: " + detail }

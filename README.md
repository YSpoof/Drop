# Drop

O [Drop](https://drop.lzart.com.br) compartilha arquivos entre dois dispositivos, direto de um para o outro, por WebRTC. É inspirado no [SnapDrop](https://github.com/SnapDrop/snapdrop/).

Um dispositivo gera um código de 4 dígitos e o outro entra com o código ou com o link. A partir daí os dois enviam e recebem arquivos e pastas. O servidor só apresenta os dispositivos um ao outro: os arquivos não passam por ele nem ficam guardados nele.

São três programas, que conversam entre si:

| Programa | Onde roda |
|---|---|
| [App web](#app-web) | No navegador, sem instalar |
| [Cliente de linha de comando](#cliente-de-linha-de-comando) | No terminal, no Linux e no Windows (x64) |
| [Aplicativo desktop](#aplicativo-desktop) | Em janela própria, no Linux e no Windows (x64) |

Este README descreve a versão 2, do branch `v2`, que ainda não foi publicada. Até ela entrar na `main`, o site e os links de download daqui entregam a versão 1.

## App web

Abra <https://drop.lzart.com.br> nos dois dispositivos. Não há cadastro.

### Uso

1. Em um, toque em **Gerar um código**. A tela mostra o código, o QR code, **Copiar link** e **Copiar código**.
2. No outro, digite o código em **Possuo um código** (o quarto dígito já conecta), abra o link ou aponte a câmera para o QR code.
3. O que você envia aparece em **Enviando** e o que chega, em **Recebendo**: lado a lado em telas largas, em duas abas nas estreitas.

| Para | Como |
|---|---|
| Enviar | **Adicionar**: **Arquivos**, **Pasta**, **Texto** ou **Colar o que copiei**. No computador, também arrastando para a página ou colando |
| Enviar uma pasta | Seguem os arquivos que ela tem no momento. Não há essa opção no Android, no iPhone e no iPad |
| Enviar um texto | Até 16.384 bytes; um texto maior vai como arquivo |
| Receber | **Baixar** ou **Baixar todos**. Com **Baixar tudo automaticamente**, nas **Configurações**, não é preciso tocar; o navegador pode perguntar, uma vez, sobre vários downloads: permita vários downloads neste site |
| Onde fica o que chega | Nos downloads do navegador, para onde vai direto enquanto chega. Vários arquivos pedidos juntos (uma pasta, **Baixar todos**) formam um zip só, que falha inteiro se um deles falhar, for cancelado ou for retirado |
| Baixar outra vez | **Baixar de novo** transfere outra vez um arquivo terminado, enquanto a conexão não cair e o outro dispositivo ainda o oferecer |
| Encerrar | **Sair da sessão** |

- O código vale enquanto quem o gerou estiver conectado e, depois de uma queda, fica reservado por 10 minutos. Depois de 5 códigos errados em um minuto, é preciso esperar.
- Ao recarregar a página, a sessão volta, mas o navegador esquece os arquivos escolhidos para envio: escolha-os de novo. Quem recebe no cliente ou no aplicativo desktop continua de onde parou.
- No navegador, um download em andamento falha se a página for recarregada ou fechada, ou se a conexão cair. Ele não recomeça sozinho: toque em **Baixar**, e o arquivo vem do zero. Um arquivo que tenha sobrado dele na pasta de downloads está incompleto.
- Se os dois não se alcançarem diretamente, conecte-os à mesma rede: não há servidor que retransmita os arquivos.
- Para mostrar o selo **LAN** (mesma rede), o navegador pergunta seu endereço público a `api.ipify.org`. O site publicado conta as visitas com o Google Analytics, sem códigos, nomes de arquivos nem textos.

No menu ficam **Configurações** (nome, modo de download e aviso ao terminar), **Estatísticas**, **Instalar o Drop** e **Sobre e doações**.

### Instalar como aplicativo

Em **Instalar o Drop**, toque em **Instalar**. No iPhone e no iPad, use o botão Compartilhar do navegador e **Adicionar à Tela de Início**; nos demais sem o botão, o menu do navegador. O Firefox no computador e os navegadores embutidos em outros apps não instalam. A mesma tela oferece o cliente e o aplicativo desktop para baixar.

- No Android, o app instalado aparece em "Compartilhar" de outros apps (até 500 arquivos e 4 GiB). Os arquivos esperam na tela inicial até haver uma conexão.
- Com **Avisar quando terminar**, uma notificação aparece quando as transferências acabam e o Drop está em segundo plano. No iPhone e no iPad, só no app instalado.
- No celular, deixe a tela aberta até terminar: o sistema pode parar a página em segundo plano.
- Instalado ou não, o Drop precisa do servidor para conectar; não há modo offline.

### Navegadores

Chrome ou Edge 119, Firefox 121, Safari 17.4, ou mais novos, em um endereço `https://` ou em `localhost`. Os testes automáticos usam o Chrome e, para a transferência e a página, também o Firefox no computador; Safari e celulares de verdade ainda não foram conferidos. Algumas janelas anônimas não têm service worker e recebem até 512 MB por vez: a página avisa o limite e indica uma janela normal de um navegador atualizado ou o aplicativo para computador.

## Cliente de linha de comando

Envia e recebe pelo terminal, no Linux e no Windows (x64). O outro dispositivo pode usar o app web, o aplicativo desktop ou outro cliente.

### Instalação

Baixe o programa:

- [Linux](https://drop.lzart.com.br/downloads/Drop-cli-linux_x64)
- [Windows](https://drop.lzart.com.br/downloads/Drop-cli-win_x64.exe)

No Linux, na pasta do arquivo baixado:

```sh
chmod +x Drop-cli-linux_x64
mkdir -p ~/.local/bin
mv Drop-cli-linux_x64 ~/.local/bin/drop
```

A pasta `~/.local/bin` precisa estar no `PATH`. No Windows, use o nome do arquivo baixado no lugar de `drop`.

No Linux, para copiar o código, o link ou um texto, instale `wl-copy`, `xclip` ou `xsel`.

### Uso

Modo interativo, com telas (precisa de um terminal):

```sh
drop
drop --host arquivo.zip
drop --code 4821
```

Sem `--host` e sem `--code` abre o menu: **Gerar um código**, **Possuo um código** e **Configurações**. Os caminhos informados são enviados na primeira sessão que conectar. Nada é baixado sem a tecla `d`.

Modo rápido, que só imprime linhas e baixa tudo o que for oferecido:

```sh
drop --quick --host arquivo.zip pasta
drop --quick --code 4821 --out recebidos
drop --quick --host arquivo.zip < /dev/null
```

- Só com arquivos para enviar, ele sai sozinho quando todos forem entregues, recusados ou falharem e não houver download pendente.
- Com uma pasta, ou sem nada para enviar, continua até você sair ou o outro dispositivo encerrar.
- Para deixar em segundo plano, use `< /dev/null`.
- Textos recebidos são impressos inteiros. O cliente não envia textos.

### Opções

| Opção | O que faz |
|---|---|
| `--host` | Gera um código e espera o outro dispositivo |
| `--code <código>` | Entra em uma sessão com um código de 4 dígitos |
| `--quick` | Modo rápido; exige `--host` ou `--code` |
| `--out <pasta>` | Pasta dos arquivos recebidos, só nesta execução |
| `--help` | Mostra a ajuda |
| `--version` | Mostra a versão |

As opções podem vir antes, entre ou depois dos caminhos, e o valor também pode ser escrito como `--code=4821`. Tudo depois de `--` é caminho:

```sh
drop --quick --host -- -notas.txt
```

### Pastas

Ao enviar uma pasta, seguem os arquivos que já estão nela e, até o fim da sessão, os novos e os alterados. Quem recebe nunca tem um arquivo substituído: a versão alterada chega ao lado da anterior, com um número no nome, como `foto (1).jpg`. Arquivos e pastas com nome iniciado por ponto e links simbólicos dentro dela são ignorados.

No Linux, arquivos novos em pastas de rede (SMB, NFS) podem não ser percebidos. Os que já estavam na pasta são enviados.

### Teclas

No menu, `↑` `↓` movem, `Enter` confirma e `q` sai. Em qualquer tela, `Ctrl+C` fecha o programa; durante uma sessão ele pede confirmação.

| Tela | Teclas |
|---|---|
| Aguardando o outro dispositivo | `c` copia o código, `C` copia o link, `Esc` ou `q` volta |
| Digitar o código | dígitos (ou cole o código ou o link), `Enter` entra, `Esc` volta |
| Configurações | `↑` `↓` movem, `Enter` confirma, `Tab` completa o caminho, `Esc` volta sem salvar |
| Lembrete de doação | `←` `→` movem, `Enter` confirma |

Na tela de transferência há três listas:

| Onde | Teclas |
|---|---|
| Todas as listas | `↑` `↓` movem, `Tab` e `Shift+Tab` trocam de lista, `e` envia um arquivo ou pasta, `q` sai da sessão |
| Quem gerou o código | `c` copia o código, `C` copia o link |
| Para baixar | `Enter` abre a pasta, `Esc` volta, `Espaço` marca, `a` marca todos, `d` baixa, `r` remove, `f` busca |
| Downloads | `x` cancela, `d` tenta de novo, `Enter` abre um texto |
| Envios | `Enter` abre a pasta, `Esc` volta, `x` ou `r` retira |
| Texto aberto | `↑` `↓` rolam, `PgUp` e `PgDn` mudam de página, `c` copia, `Esc` volta |
| Busca | digite para filtrar, `↑` `↓` escolhem, `Enter` vai ao arquivo, `Esc` cancela |
| Campo de caminho | `Tab` completa, `Enter` envia, `Esc` cancela |

Quando há confirmação, repita a tecla que a abriu para confirmar ou use `Esc` para continuar.

No modo rápido, `c` copia o código, `C` copia o link e `Ctrl+C` duas vezes seguidas sai.

### Códigos de saída

| Código | Quando |
|---|---|
| `0` | O programa fez o que foi pedido, ou você saiu (`q`, `Ctrl+C`, `SIGINT` ou `SIGTERM`) |
| `1` | Qualquer erro, com uma linha que começa com `erro:` na saída de erro |

No modo rápido, quando ele encerra sozinho ou o outro dispositivo encerra a sessão, um arquivo não entregue (inclusive recusado) ou um download que falhou dá `1`. Quando você sai, o código é `0` mesmo com transferências pendentes.

### Servidor

O cliente usa `wss://drop.lzart.com.br/ws`. Para usar outro servidor, defina `DROP_WS_URL` com um endereço `ws://` ou `wss://`:

```sh
DROP_WS_URL=ws://127.0.0.1:4321/ws drop --quick --host arquivo.zip
```

No Windows, no PowerShell:

```powershell
$env:DROP_WS_URL = "ws://127.0.0.1:4321/ws"; drop --quick --host arquivo.zip
```

O link de compartilhamento e o de atualização seguem esse endereço.

### Arquivo de configuração

| Sistema | Arquivo |
|---|---|
| Linux | `~/.config/Drop/config.json` (ou `$XDG_CONFIG_HOME/Drop/config.json`) |
| Windows | `%LocalAppData%\Drop\config.json` |

| Campo | Conteúdo |
|---|---|
| `deviceId` | Identificador do dispositivo, criado no primeiro uso |
| `deviceName` | Nome mostrado ao outro dispositivo; vazio usa o nome do computador |
| `downloadDir` | Pasta dos arquivos recebidos; vazio usa a pasta Downloads |
| `transferStats` | Totais de arquivos e bytes enviados e recebidos |
| `cli` | Contagem de aberturas e controle do lembrete de doação |
| `desktop` | Valores do aplicativo desktop, que usa o mesmo arquivo |

Nome, pasta e estatísticas podem ser alterados em **Configurações**. Um arquivo inválido é copiado para `config.json.bak` antes de ser substituído.

Os arquivos recebidos vão para a pasta de `--out`, senão para `downloadDir`, senão para a pasta Downloads do sistema. No Linux, ela vem de `XDG_DOWNLOAD_DIR` (variável de ambiente ou `user-dirs.dirs`) e, sem isso, é `~/Downloads`.

## Aplicativo desktop

Abre o Drop em uma janela própria, no Linux e no Windows (x64), usando o Chrome, o Chromium ou o Edge já instalado. Por enquanto ele foi montado e testado com o Chrome no Linux; a versão de Windows só foi compilada, nunca executada.

### Instalação

Baixe o programa:

- [Linux](https://drop.lzart.com.br/downloads/Drop-linux_x64)
- [Windows](https://drop.lzart.com.br/downloads/Drop-win_x64.exe)

É um único arquivo, sem instalador. No Linux, deixe-o em uma pasta fixa e, nessa pasta:

```sh
chmod +x Drop-linux_x64
./Drop-linux_x64
```

No Windows, abra o arquivo baixado.

O programa não é assinado. No Windows, o SmartScreen avisa antes de abrir, e o Smart App Control, quando ligado, bloqueia o programa sem permitir exceção.

No Linux, se o sistema não tiver o portal de arquivos (`xdg-desktop-portal`), as janelas de escolha precisam de `zenity`, `qarma` ou `matedialog`. Um desses três também é necessário para a caixa de mensagem de erro; sem ele, o erro aparece só no terminal e no log.

Nas **Configurações**, **Adicionar ao menu** (só no Linux) cria o item do Drop no menu de aplicativos e permite abrir arquivos com ele; **Remover do menu** apaga o item. Se você mover o programa, abra-o uma vez do novo lugar para o item ser corrigido.

Com o item no menu, o painel mostra a janela com o nome e o ícone do Drop; sem ele, com o nome do navegador.

Quando as transferências acabam e a janela do Drop não está visível ou não é a janela ativa, uma notificação aparece, sem pedir permissão. Ela é enviada pelo navegador que mostra a janela, e por isso traz o nome dele. **Avisar quando terminar**, nas Configurações, desliga.

### Navegadores

É preciso a versão 119 ou mais nova. O Drop usa o primeiro que funcionar, nesta ordem:

| Sistema | Onde procura |
|---|---|
| Linux | `google-chrome`, `google-chrome-stable`, `chromium`, `chromium-browser` e `microsoft-edge-stable`, no `PATH` |
| Windows | Chrome, Chromium e Edge, pelo caminho registrado no sistema e pelas pastas de instalação usuais |

A janela usa um perfil só do Drop: o seu perfil do navegador não é lido nem alterado.

### Uso

Arquivos e pastas entram pelas janelas **Escolher arquivos** e **Escolher pasta**, arrastando para a janela, colando ou pela linha de comando (os comandos abaixo são do Linux):

```sh
./Drop-linux_x64 arquivo.zip pasta
```

Eles vão para a lista de envio e são lidos direto do disco, sem cópia; a sessão não começa sozinha. O que não é um arquivo no disco, como uma captura de tela colada, é recusado: salve antes.

Os arquivos recebidos são salvos sozinhos na pasta de downloads, que pode ser trocada nas **Configurações** quando não há sessão. Se ela não puder ser usada, nenhuma sessão começa. **Mostrar na pasta** e **Abrir pasta de downloads** levam até eles; o Drop nunca abre um arquivo recebido.

Há só um Drop aberto por usuário. Abrir de novo traz a janela para a frente e, se houver caminhos, os coloca na lista.

Fechar a janela encerra a sessão e o programa. Com transferências em andamento, o navegador pode pedir confirmação. Um download interrompido continua de onde parou quando o mesmo dispositivo oferecer o arquivo de novo.

### Sem Chrome, Chromium ou Edge

Sem um navegador que sirva para a janela, o Drop abre em uma aba do navegador padrão. Mantenha a aba aberta. Escolher arquivos, pastas e a pasta de downloads continua funcionando, mas:

- arquivos arrastados ou colados são recusados;
- ao fechar a aba, o programa leva 10 segundos para encerrar, ou 60 se houver transferências;
- abrir o Drop de novo abre outra aba, em vez de trazer a anterior para a frente;
- uma aba fechada ou travada não é reaberta sozinha;
- as notificações dependem da sua permissão.

Para encerrar na hora, use **Sair do Drop**.

### Servidor, configuração e dados

A janela mostra uma página servida pelo próprio programa em `127.0.0.1`, em uma porta nova a cada abertura. Ele só atende programas do mesmo usuário do computador que tenham o segredo daquela execução.

Nome, pasta de downloads e estatísticas são os mesmos do cliente de linha de comando, no mesmo [arquivo de configuração](#arquivo-de-configuração).

`DROP_WS_URL` também vale aqui:

```sh
DROP_WS_URL=ws://127.0.0.1:4321/ws ./Drop-linux_x64
```

No Windows, no PowerShell: `$env:DROP_WS_URL = "ws://127.0.0.1:4321/ws"; .\Drop-win_x64.exe`. A variável vale para o programa iniciado nesse terminal, não para o iniciado pelo menu.

| Sistema | Pasta de dados |
|---|---|
| Linux | `~/.local/share/Drop` (ou `$XDG_DATA_HOME/Drop`) |
| Windows | `%LocalAppData%\Drop`, a mesma do `config.json` |

Nela ficam os perfis do navegador e o log, `desktop.log` (o da execução anterior é `desktop.log.1`). O log não guarda códigos, textos nem nomes de arquivos transferidos.

`./Drop-linux_x64 --version` mostra a versão sem abrir a janela.

## Desenvolvimento

É preciso ter Linux com systemd e Go 1.27. `make test`, `make test-web` e `make test-desktop` usam o detector de concorrência do Go, que pede o GCC; os testes de navegador também pedem o Chrome ou o Chromium. Node.js não é usado.

Os alvos do `make` passam por `scripts/run.sh`, que limita memória, processador, número de tarefas e tempo e roda com prioridade baixa.

| Comando | O que faz |
|---|---|
| `make dev` | Servidor de desenvolvimento em `http://localhost:4321` |
| `make generate` | Gera o código Go dos templates e a folha de estilos |
| `make build` | Compila o servidor em `bin/server` |
| `make build-cli` | Compila o cliente de linha de comando para Linux e Windows em `bin/` |
| `make build-desktop` | Compila o aplicativo desktop e o cliente para Linux e Windows em `bin/` |
| `make clients` | Compila os mesmos programas em `internal/downloads/files`; o servidor compilado depois os oferece em `/downloads/` |
| `make winres` | Gera os recursos do programa de Windows em `cmd/desktop` |
| `make test` | Roda os testes |
| `make test-web` | Roda os testes de `internal/web`, inclusive os de navegador |
| `make test-desktop` | Roda os testes do aplicativo desktop, inclusive os de navegador |
| `make bench` | Mede a velocidade entre dois clientes neste computador (24 transferências de 1 GiB); só com o computador livre |
| `make bench-web` | Mede a transferência no navegador; só com o computador livre |
| `make vet` | Verifica o código e a formatação e falha se um arquivo gerado estava desatualizado |

Com `DROP_FIREFOX=/caminho/do/firefox`, `make test-web` e `make test-desktop` rodam também os testes que usam o Firefox. Com `DROP_V1_BUILD=/caminho/da/compilação`, `make test-web` testa a passagem a partir da página compilada da versão 1 (o `build` do frontend do ramo `main`).

`BUILD_SHA` identifica a compilação em `drop --version`, no `--version` do aplicativo desktop e em `/health` (sem ele, `dev`):

```sh
make build-cli BUILD_SHA=abc1234
```

### Templates e estilos

`make dev` gera os templates e estilos, sobe o servidor e, a cada mudança, gera de novo, reinicia e recarrega as páginas abertas. Ele não tem limite de tempo; `Ctrl+C` encerra.

Os arquivos gerados fazem parte do repositório: depois de mudar um template (`*.templ`) ou `internal/web/styles/app.css`, rode `make generate` e inclua o resultado no commit. Não use `templ generate`, que grava os arquivos sem a parte do templstack.

Na primeira vez, `make generate`, `make dev` e `make vet` baixam o compilador do Tailwind CSS (cerca de 100 MB, com o hash verificado) para `~/.cache/templstack`. `make build` não precisa dele.

Em desenvolvimento, as páginas só respondem em `localhost`, em nomes terminados em `.localhost` e em endereços IP. Para abrir por outro nome, como o de um túnel, informe-o em `TEMPLSTACK_DEV_HOSTS` (vários são separados por vírgula):

```sh
TEMPLSTACK_DEV_HOSTS=dev.example.com make dev
```

### Servidor local

```sh
make build
bin/server
```

O servidor atende em todas as interfaces, só em HTTP. Em outro terminal:

```sh
curl http://localhost:4321/health
```

A resposta é `{"ok":true,"sha":"dev"}`. As [variáveis de ambiente](#variáveis-de-ambiente) são as mesmas da produção. Sem `make clients` antes da compilação, os endereços em `/downloads/` respondem 404.

## Publicar uma versão

Quando os clientes instalados (linha de comando e desktop) precisarem avisar que há atualização, aumente em 1 o número `ClientVersion` em `internal/build/build.go` antes de compilar o servidor e os clientes.

O servidor informa esse número a cada cliente que conecta (mensagem `welcome`). Um cliente com número menor mostra "Há uma versão nova do Drop" com o link de download: no modo interativo, no menu e na tela de espera; no modo rápido, em uma linha na saída de erro. A sessão continua normalmente. O aplicativo desktop mostra o aviso na janela, com o link do arquivo novo; ele não se atualiza sozinho.

## Servidor em produção

A imagem (`Dockerfile`) é `scratch` com um único executável, que traz a página, os arquivos dela e os quatro programas para download. Não usa volume e atende na porta `4321`. O argumento de build `BUILD_SHA` identifica o servidor e os clientes.

Um push na `main` aciona `.gitea/workflows/deploy.yml`: ele monta a imagem com o commit, envia ao registro e atualiza o serviço no Swarm. Nenhum teste roda ali. Se a montagem falhar, a versão no ar continua.

### Variáveis de ambiente

| Variável | Padrão | O que é |
|---|---|---|
| `PORT` | `4321` | Porta |
| `DROP_CLIENT_IP_HEADER` | vazio; na imagem, `CF-Connecting-IP` | Cabeçalho com o endereço do cliente; vazio usa o da conexão |
| `DROP_ALLOWED_ORIGINS` | vazio | Outras origens aceitas em `/ws`, separadas por vírgula |
| `DROP_STUN_URLS` | `stun:stun.l.google.com:19302` | Servidores STUN, separados por vírgula |

Ao iniciar, o log diz de onde vem o endereço dos clientes, por exemplo `client addresses from header CF-Connecting-IP`.

### Somente atrás do túnel

A porta não pode ser alcançada a não ser pelo Cloudflare Tunnel. O servidor acredita no cabeçalho `CF-Connecting-IP`: quem chegasse direto escolheria o próprio endereço e escaparia do limite de códigos errados e de conexões. O túnel também fornece o HTTPS, que o navegador exige. Sem o túnel, defina `DROP_CLIENT_IP_HEADER` vazio.

### Uma instância só

Códigos, pareamentos e limites ficam na memória, e a página só funciona com os arquivos da mesma compilação. Use uma réplica, com atualização `stop-first` (o padrão do Swarm). Ao reiniciar:

- transferências em andamento continuam pela conexão direta;
- os códigos se perdem: links já enviados param de valer, e quem estava esperando recebe um código novo;
- os clientes reconectam sozinhos, e uma página antiga é recarregada quando volta à tela inicial sem nada pendente.

### Google Analytics

Só uma compilação com `BUILD_SHA` conta visitas, na propriedade fixada em `cmd/server/main.go`. Nas configurações dessa propriedade, desligue antes de publicar:

- a **medição otimizada** (*enhanced measurement*), que envia por conta própria os endereços dos links clicados e os nomes dos arquivos baixados, e um link em um texto recebido é conteúdo do usuário;
- a **coleta de dados fornecidos pelo usuário** (*user-provided data*), que procura e-mails na página, onde ficam os textos recebidos.

### Depois de publicar

```sh
curl https://drop.lzart.com.br/health
for f in Drop-cli-linux_x64 Drop-cli-win_x64.exe Drop-linux_x64 Drop-win_x64.exe; do
  curl -sI -o /dev/null -w "%{http_code} $f\n" "https://drop.lzart.com.br/downloads/$f"
done
```

- `/health` mostra o commit publicado, e os quatro downloads respondem `200`.
- Um celular e um computador em redes diferentes se conectam.
- Com a aba de rede do navegador aberta, clicar em um link de um texto recebido e receber um texto com um e-mail não geram requisição ao Google Analytics.

Quem usava a versão 1 no navegador, inclusive como app instalado, passa sozinho para a 2, sem o nome e as estatísticas antigos. O cliente de linha de comando e o aplicativo desktop da versão 1 precisam ser baixados de novo.

### Voltar para a versão 1

Rode de novo o workflow do último commit da versão 1 ou aponte o serviço para a imagem dele, no servidor do Swarm:

```sh
docker service update stack_<IMAGE_NAME> --image <REGISTRY>:5000/<IMAGE_NAME>:<commit>
```

`IMAGE_NAME` e `REGISTRY` são os do workflow. Os navegadores que já tinham passado para a 2 carregam a página da versão 1 pela rede, e o service worker dela volta a valer e apaga o que a 2 guardou em cache. Os links de download voltam a entregar a versão 1.

## Licença

[MIT](LICENSE).

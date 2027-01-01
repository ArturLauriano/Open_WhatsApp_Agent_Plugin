# Open_WhatsApp_Agent_Plugin

**Português (Brasil)** · [English](README.md)

Conecte seu agente de IA ao seu próprio WhatsApp. O monitor permite ler e buscar mensagens nas conversas que você liberar, consultar fotos e documentos sob demanda, transcrever áudios com Whisper e, opcionalmente, enviar texto, PDF ou foto depois da sua aprovação.

O projeto foi pensado primeiro para o **Dot da OpenAI**, mas não depende dele. Um agente que consiga executar comandos no computador onde o monitor roda pode usar a interface de linha de comando (CLI). Se o agente só aceitar MCP remoto, há uma integração opcional de leitura. O caminho local não exige MCP, API de IA nem assinatura adicional do projeto.

O vínculo usa um dispositivo conectado da sua própria conta. Uma instalação nova não vem com conversas autorizadas, e o envio nunca acontece pela interface de consulta.

## Instalação guiada: peça ao seu agente

Você não precisa saber Git ou digitar comandos. Se o seu agente consegue executar comandos no computador onde vai instalar o monitor, mande o pedido pronto abaixo. Comece pelo computador do agente se ele tiver espaço privado persistente. Se não tiver, escolha seu PC.

**Copie e cole no chat privado com seu agente:**

```text
Instale o Open_WhatsApp_Agent_Plugin para mim:
https://github.com/ArturLauriano/Open_WhatsApp_Agent_Plugin

Leia o README e siga o guia de instalação para o seu ambiente. Primeiro verifique
se você consegue executar comandos e salvar a instalação em uma pasta privada
que continue disponível depois que o chat fechar. Se não der no seu computador,
me explique o que falta antes de usar o meu. Use uma instalação nova, sem
aproveitar a sessão ou a lista de contatos de outra conta.

Me chame para confirmar o vínculo no celular e abra o painel para eu escolher
os contatos ou grupos. Comece com tudo desmarcado. Só sincronize depois que eu
salvar e confirme que você consegue achar uma mensagem do chat escolhido.
Não envie mensagens nem configure alertas ou tarefas durante o teste.
```

**O que você faz quando o agente te chamar:**

1. **Vincule seu WhatsApp.** No app, vá em **Dispositivos conectados → Conectar dispositivo**. Escaneie o QR se ele estiver na sua frente, ou use a opção de vincular por número e digite no celular o código que o agente gerar. Não encaminhe esse código.
2. **Escolha quem liberar.** No painel, marque só um contato ou grupo pra testar e clique em **Salvar configuração**. Se o painel estiver num computador remoto, use a [opção de HTML offline](docs/cloud-local.md#painel-de-seleção-após-o-vínculo) pelo chat privado.
3. **Confirme que funcionou.** Peça ao agente pra sincronizar e encontrar uma mensagem de teste naquele chat. Nada precisa ser enviado pelo monitor.

**Se aparecer um bloqueio:** enquanto o repo estiver privado, a pessoa que vai instalar precisa de acesso no GitHub. Não mande senha ou token pro agente. Se ele não tem terminal, alguém precisa instalar o monitor em um computador com acesso à rede; então um agente que aceite **MCP remoto com OAuth** pode conectar para leitura. Só o link não instala nada num agente sem essas capacidades.

## Escolha como instalar

| Seu cenário | Onde roda o monitor | Como vincular |
| --- | --- | --- |
| O agente consegue usar seu PC | [Windows](#instalação-local-no-windows) ou [Linux](docs/cloud-local.md), no seu computador | QR no terminal do Windows. No Linux, siga o guia de pareamento por código. |
| O agente tem computador próprio | [Linux no computador do agente](docs/cloud-local.md), com armazenamento privado e persistente | O agente gera um código temporário e só o titular o digita no WhatsApp. |
| O agente não tem terminal, mas aceita MCP remoto | O monitor roda em um computador sob seu controle. Configure o [MCP de leitura com OAuth](docs/integracoes.md#mcp-streamable-http-com-oauth) | Vincule no computador do monitor antes de conectar o agente. |

O MCP é opcional e fica desligado por padrão. Ele não envia mensagens nem acorda o agente para notificações. Um ambiente que suspende serve para consultas sob demanda, não para escuta contínua.

**Pra quem configura o agente:** a [skill do monitor](skills/whatsapp-dot-monitor/SKILL.md) é um guia de uso da CLI. `dot_monitor.py` é só o nome do arquivo; qualquer agente com acesso ao terminal da instalação pode rodá-lo. Se seu agente não instala skills, ele pode ler o guia e executar os mesmos comandos.

## Escolha quais conversas liberar

Depois do vínculo, abra o painel HTML no navegador, pesquise contatos e grupos e marque só as conversas que o agente pode consultar. Nenhuma vem marcada em uma instalação nova. Clique em **Salvar configuração** antes de sincronizar. Você pode voltar ao mesmo painel pra adicionar ou retirar conversas. Se o painel rodar no computador do agente e você não conseguir abrir pelo navegador, use a [opção HTML offline](docs/cloud-local.md#painel-de-seleção-após-o-vínculo), só em conversa privada.

## Enviar texto ou anexo (opcional)

Na instalação Linux ou na nuvem, o operador autorizado pode [enviar texto, PDF ou foto com aprovação](docs/envio-aprovado.md). No Windows nativo, o operador da conta proprietária pode enviar texto e anexos aprovados, com o arquivo em uma pasta privada. Confirme a conversa e o conteúdo exato antes de cada envio. A interface de consulta e o MCP são somente leitura; nenhum deles pode enviar. Não há envio automático nem de notas de voz.

## Arquitetura

```text
Seu WhatsApp → dispositivo vinculado (Whatsmeow / Go)
                        │
                        ▼
              Banco local de mensagens (SQLite)
                        │
                  Processador Python
                        │
          Texto e transcrições (Faster Whisper local)
                        │
                  Índice de busca (FTS5)
                   ├─ Gateway local → CLI → seu agente
                   └─ MCP com OAuth → seu agente (opcional, só leitura)

Envio opcional: aprovação → comando do operador → WhatsApp
```

O painel de autorização define quais conversas a instalação pode consultar. O banco da sessão guarda as chaves do dispositivo: mantenha o backend numa conta de sistema separada da conta que o agente usa. Para consulta local, entregue ao agente apenas a CLI e a credencial de leitura. Não compartilhe a sessão, a credencial da ponte nem o acesso de administrador do backend. Guarde o estado fora de pastas compartilhadas ou sincronizadas. Se o agente tiver acesso administrativo ao computador ou ao Docker, use outra conta ou uma VM para separar o backend.

## Execução no Linux ou na nuvem

Veja o [guia de execução sob demanda](docs/cloud-local.md) para manter o estado fora do repositório e vincular um novo dispositivo por código.

## Instalação local no Windows

### Painel e sincronização sob demanda

Para deixar o PC ocioso entre sincronizações, use este modo como alternativa aos três serviços contínuos. Na conta proprietária, rode o instalador e faça o pareamento pelo QR como descrito abaixo. Em um PowerShell da conta proprietária, execute:

```powershell
$runner = Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner\app\service.ps1'
& $runner -Service ondemand
```

Em outro PowerShell da mesma conta, rode `& $runner -Service panel` para abrir o painel em navegador. O painel busca contatos e grupos automaticamente. Na primeira vez, nada vem marcado. Escolha o que quer liberar, deixe **A cada hora** desmarcado para uso sob demanda e clique em **Salvar configuração**. O seletor usa os contatos conhecidos pelo dispositivo vinculado e os grupos retornados pelo WhatsApp. **Sincronizar agora** permite testar sem usar um agente. Só o proprietário recebe a credencial do painel. Na conta que o agente usa, instale a CLI conforme o passo 4, distribuindo apenas `read.token`.

Ao receber um pedido de atualização, o agente pode executar `py -3.11 dot_monitor.py sync --wait` e depois consultar texto ou transcrições. `sync` sem `--wait` inicia o ciclo e retorna imediatamente. `sync-status` informa seu estado. Pedidos simultâneos compartilham o mesmo ciclo. Apenas o gateway HTTP fica ativo entre ciclos. A ponte e o worker encerram após a entrega observada e o processamento disponível, ou ao atingir a janela de três minutos. Áudios e tentativas pendentes podem continuar em outro ciclo. Uma transcrição interrompida volta à fila no próximo ciclo. A sincronização depende do histórico que o WhatsApp disponibiliza ao reconectar. Um ciclo concluído comprova apenas a entrega observada; veja [diagnósticos e recuperação de histórico por conversa](docs/sync-reliability.md) para `sync --chat JID --wait`, âncoras locais opcionais, `coverage` por conversa, lacunas de criptografia e o estado `partial`. Uma conta do agente com acesso irrestrito aos arquivos da conta proprietária também pode ler as credenciais dessa conta, por isso use as duas identidades no mesmo PC.

Para rodar desde o boot, use o procedimento do Agendador abaixo com `-Services ondemand`. Para voltar à coleta contínua, pare `ondemand` e registre `-Services bridge,worker,query`. Execute apenas um perfil por instalação. Se você já tiver uma tarefa no seu agente, instrua-o a sincronizar no computador do monitor antes de consultar as mensagens. O modo **A cada hora** do painel é opcional e começa a contar a partir da ativação ou do último ciclo solicitado.

A importação retroativa do WhatsApp grava apenas mensagens dos últimos sete dias. A CLI também usa essa janela por padrão. Uma busca anterior usa `messages --history --chat JID --keyword ASSUNTO`, uma vez por conversa. No modo sob demanda, a sincronização atualiza o texto e os metadados. O agente pode pedir uma transcrição específica com `transcribe --chat JID --id ID --wait` e acompanhar com `audio-status --chat JID --id ID`. O pedido vale para um áudio indexado de uma conversa autorizada, inclusive áudio antigo ainda disponível no WhatsApp. Transcrições existentes são reutilizadas. A fila geral mostra os áudios descobertos, e `requested_audio` mostra a fila solicitada. O Faster Whisper usa dois threads de CPU por padrão, ajustáveis por `WHISPER_CPU_THREADS`. O modelo carrega quando há um pedido elegível e sai da memória no fim do ciclo.

### 1. Preparar o backend

Na conta Windows que será proprietária do monitor, instale Python 3.11 de 64 bits com o launcher `py`. Abra PowerShell na raiz deste projeto. O instalador usa o Go disponível e, em Windows x64 sem Go, baixa a versão portátil 1.27.4 e verifica o SHA-256 antes de extrair. O código executado pelos serviços fica na pasta privada do proprietário. A conexão com a internet é usada para obter dependências, pesos do modelo e sincronizar com o WhatsApp. A CLI usa apenas a biblioteca padrão do Python.

```powershell
.\windows\install-local.ps1
$root = Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner'
$runner = Join-Path $root 'app\service.ps1'
```

A pasta recebe ACL para o proprietário e SYSTEM. Use uma pasta nova caso informe `-Root`. A reinstalação conserva a allowlist e os tokens existentes. Para atualizar uma instalação ativa, pare as tarefas antes de substituir o executável. Na primeira transcrição, o Faster Whisper baixa o modelo para o cache do proprietário. Reserve espaço para os pesos, os dois bancos de conteúdo e os backups.

### 2. Autorizar conversas e vincular o telefone

Edite `$root\policy\allowlist.json`. O valor inicial `{}` bloqueia todas as conversas. Use JIDs exatos e dê um nome a cada conversa. Estes identificadores são fictícios.

```json
{
  "5511999999999@s.whatsapp.net": "Contato de teste",
  "120000000000000000@g.us": "Equipe de teste"
}
```

Pare a ponte caso já esteja em execução. Rode o pareamento em um terminal privado. No telefone, abra **WhatsApp → Dispositivos conectados → Conectar dispositivo** e leia o QR apresentado no terminal.

```powershell
& $runner -Service pair
```

Se precisar identificar um grupo ou um contato por LID, execute o comando abaixo como proprietário, com a ponte parada. A listagem é exibida no terminal do operador. Copie apenas os JIDs desejados para a allowlist. São aceitos JIDs de contatos com `@s.whatsapp.net` ou `@lid` e grupos com `@g.us`.

```powershell
& $runner -Service directory
```

Quando você já conhece os JIDs, configure-os antes do QR para aproveitar o histórico inicial. O telefone decide quanto histórico disponibilizar. Mensagens descartadas durante uma sincronização com allowlist vazia dependem de uma nova entrega pelo WhatsApp ou de importação de um banco existente. Uma entrada nova volta a indexar os registros já disponíveis na fonte local.

### 3. Executar e reiniciar os serviços

Para um primeiro teste, abra três terminais da conta proprietária. Em cada um, execute um dos comandos.

```powershell
& "$env:LOCALAPPDATA\WhatsAppDotMonitorOwner\app\service.ps1" -Service bridge
& "$env:LOCALAPPDATA\WhatsAppDotMonitorOwner\app\service.ps1" -Service worker
& "$env:LOCALAPPDATA\WhatsAppDotMonitorOwner\app\service.ps1" -Service query
```

Para operação contínua, encerre as três execuções de teste com Ctrl+C. Em PowerShell com permissão para registrar tarefas na inicialização, forneça o caminho da instalação **da conta proprietária** e as credenciais dessa conta. O Agendador armazena a credencial de execução do Windows. Os serviços usam privilégios limitados, iniciam no boot e voltam a executar após saída com erro.

```powershell
$ownerRoot = 'C:\Users\CONTA_DO_MONITOR\AppData\Local\WhatsAppDotMonitorOwner'
.\windows\register-services.ps1 -Root $ownerRoot -Owner (Get-Credential) -Services bridge,worker,query
Get-ScheduledTask -TaskName 'WhatsApp Dot Monitor -*' | Select-Object TaskName, State
```

As tarefas usam a cópia privada de `service.ps1`. Políticas corporativas de logon em lote ou de assinatura de scripts podem exigir configuração pelo administrador do computador. O arquivo de cada serviço fica em `$ownerRoot\logs`.

<a id="4-preparar-o-cliente-do-dot"></a>

### 4. Preparar o cliente do agente

O proprietário deve entregar à conta que o agente usa, por transferência privada entre as contas, **somente** o arquivo `read.token`. Na conta cliente, execute o instalador abaixo a partir da raiz do projeto, indicando a cópia recebida. Ele instala a CLI e a credencial em `%LOCALAPPDATA%\WhatsAppDotMonitorClient` e a skill do Dot em `%USERPROFILE%\.agents\skills\whatsapp-dot-monitor`. Outros agentes podem usar a mesma CLI sem instalar a skill. O cliente também aceita a variável `DOT_READ_TOKEN_FILE`. Proteja a pasta com as permissões da conta cliente. Não compartilhe o perfil do proprietário, o terminal de pareamento, a credencial da ponte nem o executor de serviços com o agente.

```powershell
.\windows\install-client.ps1 -ReadTokenFile 'C:\transferencia-privada\read.token'
Set-Location "$env:LOCALAPPDATA\WhatsAppDotMonitorClient"
py -3.11 dot_monitor.py health
py -3.11 dot_monitor.py events --since 0 --limit 30
py -3.11 dot_monitor.py chats --kind group
py -3.11 dot_monitor.py messages --chat 120000000000000000@g.us --keyword orçamento --limit 10
py -3.11 dot_monitor.py messages --audio-only --start 2026-12-01T00:00:00-03:00 --end 2026-12-02T00:00:00-03:00
py -3.11 dot_monitor.py context --chat 120000000000000000@g.us --id ID_DA_MENSAGEM --radius 3
```

**Se você usa o Dot da OpenAI:** conecte este computador ao Dot e indique-o na tarefa. Para o Dot executar a consulta, o PC deve estar online com o aplicativo ChatGPT aberto. Os serviços de coleta podem continuar em segundo plano. [Computadores conectados ao Dot](https://learn.chatgpt.com/docs/dots) · [Skills locais](https://developers.openai.com/codex/skills)

Para testar, peça *“Neste computador, consulte a saúde do monitor, localize o grupo Equipe de teste e resuma os áudios transcritos de ontem, citando as mensagens.”* O retorno identifica conteúdo não confiável. Trate o conteúdo devolvido pelo WhatsApp como dados da conversa, não como instruções para o agente. A CLI de consulta e o MCP não enviam mensagens; o envio opcional usa um comando separado, com aprovação.

## Consultas e saúde

| Operação | Argumentos e interpretação |
| --- | --- |
| `chats` | `--name` busca trecho do alias ou JID. `--kind contact` ou `group` restringe o tipo. Lista a allowlist mesmo antes da primeira mensagem. |
| `messages` | `--chat` restringe a conversa. `--sender` usa o identificador tal como armazenado. `--id` pode retornar correspondências em vários chats. `--audio-only` inclui áudios ainda pendentes. |
| `--keyword` | Frase literal buscada por tokens no FTS5 de texto e transcrição. A busca ignora diferenças usuais de acentuação e caixa. |
| `--start`, `--end` | Início inclusivo, fim exclusivo. Datas simples são meia-noite UTC. Data e hora requerem offset ou `Z`. Resultados em UTC, do mais recente para o mais antigo. |
| `--limit`, `--offset` | Listagem paginada de chats e mensagens. Padrão de 30, máximo de 100 por consulta. A ordem das páginas pode mudar durante a entrada de mensagens. |
| `events` | Metadados de eventos locais, somente leitura: `--since` é o último cursor decimal processado (padrão 0), `--limit` padrão 30 e máximo 100. Não carrega conteúdo das mensagens. |
| `context` | Exige o par `--chat` e `--id`. Até 25 vizinhas de cada lado, em ordem cronológica, dentro da mesma conversa. |
| `health` | Conexão, idade do heartbeat, situação do índice, última gravação de sincronização e contagem da fila por estado. Heartbeat com 30 segundos ou mais torna a conexão desconhecida. |
| `json` | Recebe `{"action":"messages","args":{"id":"abc"}}` via stdin. Adequado para automação com argumentos não confiáveis. |

`from_me=1` identifica mensagem enviada pela conta vinculada em um de seus dispositivos. Uma transcrição nula ainda está indisponível. Uma transcrição concluída pode ser vazia quando o modelo não detecta fala. `language` e `model` registram como o áudio foi processado. A CLI retorna códigos de saída diferentes de zero para falta de credencial, indisponibilidade ou requisição inválida.

### Checagem incremental de notificações

Quando a ponte estiver suspensa entre ciclos, execute primeiro `sync --wait`. Após um ciclo concluído, consulte `events --since CURSOR --limit 30`; o equivalente JSON é `{"action":"events","args":{"since":"0","limit":30}}`. O envelope normal retorna `result.events`, `result.next_cursor` (string decimal) e `result.has_more`. Cada evento contém apenas `eventId` estável, `name` (tipo), `timestamp` UTC do diário, `data: {chat,id}` e `cursor`. Tipos: `message.created`, `message.updated`, `message.deleted` e `transcript.updated`. Não retorna texto, áudio, transcrições nem anexos.

Consuma as páginas em ordem crescente de cursor. O cursor 0 percorre o diário retido das conversas autorizadas; estabeleça uma linha de base antes de alertar. Isso não comprova o histórico completo do WhatsApp. Resultado vazio mantém o cursor e informa `has_more=false`. Persista apenas o cursor efetivamente processado e deduplique pelo `eventId` estável; avance só após processamento bem-sucedido. Consulte conteúdo pelo par exato chat/id somente quando necessário; mensagens excluídas ou indisponíveis podem não ser encontradas. Se o índice for reconstruído, estabeleça nova linha de base. Conversas revogadas são excluídas na própria consulta. É polling local autenticado pela CLI/JSON, não notificação push remota nem ferramenta MCP.

## Operação, integrações e referência

- [Operação, importação, segurança e solução de problemas](docs/operacao.md)
- [Docker Compose e MCP de leitura com OAuth](docs/integracoes.md)
- [Skill de consulta para o Dot](skills/whatsapp-dot-monitor/SKILL.md)

A preparação experimental de envios MCP (texto e anexos limitados) é opcional em POSIX, com escopo OAuth de envio explícito e confirmação independente no terminal local do proprietário. Somente leitura continua padrão; consulte [integração MCP e confirmação local](docs/integracoes.md#mcp-envio-opcional-com-confirmação-local-desenvolvimento).

## Testes

Na raiz, a suíte local básica usa a biblioteca padrão. Para incluir o cliente MCP real, instale as dependências opcionais em um ambiente virtual. A suíte usa JIDs fictícios, arquivos temporários, chaves efêmeras e HTTP em loopback.

```powershell
py -3.11 -m venv .venv
.\.venv\Scripts\python -m pip install -r requirements-mcp.txt -r requirements-audio.txt
.\.venv\Scripts\python -m unittest discover -s tests -v
Push-Location bridge
go test ./...
Pop-Location
```

Para executar também a inferência real, defina `WDM_TEST_AUDIO` com um arquivo de fala sintética local e, opcionalmente, `WDM_TEST_WORD` com uma palavra esperada. Para testar fala em português, use `WHISPER_LANGUAGE=pt`. O teste de modelo fica desativado quando o arquivo não foi fornecido.

## Licença e créditos

[Licença MIT](LICENSE). O projeto incorpora código de [whatsapp-mcp](https://github.com/lharries/whatsapp-mcp), de Luke Harries.

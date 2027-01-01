# Integrações opcionais

## Execução com Docker Compose

Uma alternativa à instalação nativa é executar o backend em um Docker Engine com Compose v2 e contêineres Linux. A conta que controla o daemon deve ser separada da conta do Dot. Os dados ficam em volumes nomeados. No Windows, Docker Desktop precisa ter o mecanismo Linux operacional. Para reinício depois de boot, configure também a inicialização do próprio mecanismo. Compose usa `restart: unless-stopped`.

Na conta do operador, em PowerShell na raiz do projeto:

```powershell
py -3.11 admin_setup.py
$env:WDM_CONFIG = Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner'
docker compose build bridge worker query
# Edite WDM_CONFIG/policy/allowlist.json antes do primeiro sincronismo.
docker compose run --rm --no-deps bridge pair
docker compose up -d bridge worker query
docker compose ps
```

Em Linux, use `python3 admin_setup.py`, `export WDM_CONFIG="$HOME/.config/WhatsAppDotMonitorOwner"` e `export WDM_UID="$(id -u)"` com um usuário comum. O UID de build deve conseguir ler os arquivos privados e escrever nos volumes. Para consultar sua agenda de configuração, pare a ponte, execute `docker compose run --rm --no-deps bridge directory`, ajuste a política e reinicie a ponte. Use `docker compose logs --tail 30 worker` para diagnóstico. O cliente Windows usa a mesma porta e o mesmo esquema de credencial descritos no README. Preserve os volumes ao parar a instalação.

O serviço `query` publica a porta 8790 apenas em loopback. A porta privada 8091 da ponte permanece na rede interna dos serviços, sem publicação no host. O perfil MCP publica 8791 em loopback para um proxy ou transporte autorizado. O perfil `mcp` fica desativado por padrão.

## MCP Streamable HTTP com OAuth

As cinco ferramentas são `chats`, `messages`, `context`, `health` e `coverage` (registros observados por JID exato; não prova de cobertura integral). Usam a mesma validação e projeção da CLI e são anunciadas como leitura. O recurso HTTP em `/mcp` exige access token JWT RS256 assinado por um emissor configurado. Verifica assinatura, expiração, issuer, audience, subject do proprietário e scope `whatsapp.read`. O SDK fornece metadados de recurso protegido e desafio de autenticação. A credencial local da CLI é independente do OAuth.

Para habilitar, use um servidor de autorização OAuth sob seu controle ou já disponível. Ele deve fornecer discovery, fluxo de autorização compatível com o cliente (incluindo PKCE), access tokens RS256 e o scope solicitado. Registre o cliente e o redirect URI que o ChatGPT indicar, conforme as regras do emissor. Configure o **access token** com audiência igual à URL completa de `/mcp` e subject do proprietário. Exporte apenas a chave pública PEM do emissor para `$env:WDM_CONFIG\oauth-public.pem`. Rotacione essa chave e reinicie o serviço quando o emissor trocar a chave de assinatura.

```powershell
$env:OAUTH_ISSUER = 'https://login.exemplo.org/realms/pessoal'
$env:OAUTH_OWNER_SUB = 'SUBJECT_DO_PROPRIETARIO'
$env:MCP_RESOURCE = 'https://monitor.exemplo.org/mcp'
docker compose --profile mcp up -d --build mcp
```

No Windows nativo, instale `requirements-mcp.txt` no venv privado, configure as mesmas variáveis no ambiente do serviço e execute `& $runner -Service mcp`. Para persistência, registre a tarefa `mcp`. Coloque o endpoint e o caminho de descoberta `/.well-known/oauth-protected-resource/mcp` atrás de HTTPS, encaminhando para `127.0.0.1:8791` e preservando o host público. Um túnel compatível também precisa preservar descoberta, audiência e autenticação. Teste com cliente MCP autenticado antes de conectar o ChatGPT. A conta e o workspace determinam a disponibilidade de servidores personalizados. [Conexão e verificação no ChatGPT](https://developers.openai.com/plugins/deploy/connect-chatgpt)

## Polling local de eventos

O diário transacional do índice é consultável em polling local autenticado por `python dot_monitor.py events --since CURSOR --limit 30`. A consulta retorna `result.events`, `result.next_cursor` (string decimal) e `result.has_more` sem carregar conteúdo de mensagens. Cursor inicial 0 percorre o diário retido; avance após processar cada página. Eventos vazios não avançam o cursor. A autorização atual é aplicada em cada consulta. Não é ferramenta MCP nem entrega remota. Consulte o [guia de consultas](../README.pt-BR.md#checagem-incremental-de-notificações).


## MCP: envio opcional com confirmação local (desenvolvimento)

Por padrão, o MCP permanece somente leitura. A variante experimental de execução nativa POSIX (Linux) permite optar por leitura + preparação de envio. O emissor OAuth externo deve apresentar consentimento explícito do proprietário e emitir tokens RS256 com `whatsapp.read` e, somente para clientes de envio consentidos, `whatsapp.send`. O servidor não é emissor OAuth, não cria tokens e não concede escopo adicional. O SDK MCP 1.30.0 usa os mesmos escopos obrigatórios no middleware e nos metadados do recurso protegido; por isso os metadados anunciam apenas `whatsapp.read`. Para a escolha leitura + envio, configure explicitamente o cliente e o emissor para solicitar os dois escopos; não há negociação automática de escopo adicional nem garantia de que um cliente ofereça essa configuração. Um token de envio ainda precisa de `whatsapp.read`. Um token somente leitura não consegue preparar ou consultar rascunhos de envio, mesmo se as ferramentas estiverem visíveis no catálogo quando o operador habilita o recurso.

No ambiente privado do proprietário, crie um diretório absoluto, sem symlinks, com modo 0700. Defina `MCP_ALLOW_SEND=1` e `MCP_SEND_DIR` para esse diretório ao iniciar o servidor MCP nativo com as dependências existentes. `MCP_ALLOW_SEND=0` (padrão) não anuncia as ferramentas de envio. O recurso não foi habilitado no Compose nem no Windows; a revisão local é POSIX. Mantenha o servidor atrás de HTTPS conforme o fluxo anterior. Não exponha o executor proprietário nem o terminal de aprovação a agentes remotos.

Ferramentas experimentais:
- `prepare_send(request_id, phone, text, attachment_name?, attachment_base64?, attachment_mode?)`: ID aleatório de 32 caracteres hex minúsculos gerado pelo cliente, número internacional completo (somente dígitos), texto/legenda UTF-8 de até 4096 bytes. Anexo opcional documento ou foto (`document` / `photo`), bytes base64 de até 8 MiB, nome simples, sem caminho ou URL. Foto deve ser JPEG, PNG ou WebP. Grupos não são suportados neste fluxo. Não envia; retorna `pending_owner_approval`, ID, prazo de validade de 15 minutos e hash do conteúdo canônico. O mesmo ID com o mesmo conteúdo é idempotente, alteração é rejeitada. Limite de oito pendências e diário finito.
- `send_status(request_id)`: apenas ID, estado, validade e hash. Nunca devolve texto ou anexo. Estados `pending_owner_approval`, `expired`, `attempt_unknown` e `accepted_by_whatsapp`. Este último significa aceite do servidor, não entrega/leitura. Não existe ferramenta de aprovação ou execução remota.

Somente o proprietário, em terminal local interativo, revisa destino, texto integral JSON escapado e hash. Se houver anexo, inspecione os bytes exatos em um visualizador seguro, sem executá-los. No mesmo ambiente privado (inclusive `WDM_STATE` da instalação autorizada), execute:

```bash
python -m monitor.mcp_send approve REQUEST_ID
```

O programa exige digitação da confirmação exata mostrada, revalida integridade e validade, reserva um único envio e chama o modo do operador existente. Em caso de resultado incerto, **não envie novamente nem gere outro ID para a mesma mensagem**; o operador consulta o diário de envio original. Se a resposta não foi confirmada, mantém `attempt_unknown`. Uma aprovação no chat do agente, um ID inventado ou um token OAuth não autoriza envio. O limite de confiança é a identidade do sistema operacional: não conceda conta do proprietário, acesso a disco, ferramentas de shell ou terminal do operador a agentes remotos. Um PTY acessível ao próprio agente não é um canal humano independente. Revogar o escopo e desligar o recurso bloqueia novas consultas remotas; não expõe nenhuma rotina de envio por HTTP.

Rascunhos e anexos temporários ficam no diretório proprietário protegido; a limpeza dos expirados ocorre na próxima consulta/operação. Hashes e estados preservam o histórico de IDs para impedir repetição. Proteja backups/disco; não publique rascunhos, arquivos temporários, credenciais nem estados. Não há notificações push ou acordar o agente nesta implementação. O comando de eventos local existente continua separado.

Esta implementação foi desenvolvida e testada com cliente MCP Python SDK genérico e fixture sintética; integrações específicas de outros produtos, emissor OAuth real, produção e WhatsApp real não foram validados.

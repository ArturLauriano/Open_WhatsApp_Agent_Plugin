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

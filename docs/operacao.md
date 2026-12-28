# Operação local

## Contas, arquivos e acesso

| Componente | Conteúdo e acesso |
| --- | --- |
| `session/whatsapp.db` | Credenciais do dispositivo vinculado. A ponte abre esse banco. Só o proprietário do backend deve ter acesso administrativo. |
| `source/messages.db` | Mensagens, chaves e referências privadas para download de mídia. Ponte com escrita, worker com leitura. |
| `index/transcriptions.db` | Projeção de campos consultáveis, transcrições, índice FTS5, fila, cursores e referências de eventos. Gateway e MCP abrem o arquivo em modo somente leitura. |
| `policy/allowlist.json` | Política escrita pelo proprietário. Alias estável permite localizar contatos e grupos sem publicar a agenda do telefone. |
| `bridge.token`, `read.token` | Credenciais independentes. A primeira autoriza o worker a obter áudios. A segunda autoriza o cliente local a consultar a projeção. |
| `models` | Cache do Faster Whisper. Pode ser compartilhado entre execuções da mesma conta. |

A instalação nativa executa os serviços na identidade do proprietário. A separação obrigatória para um Dot com acesso geral a arquivos ocorre na conta de sistema do **cliente**. No Compose, apenas a ponte recebe o volume de sessão. Em ambos os casos, a CLI fala com o gateway e recebe campos enumerados. Aplique criptografia de disco (por exemplo, BitLocker) e a mesma proteção aos backups. Os arquivos SQLite usam o formato convencional, sem criptografia própria.

O gateway local exige bearer token, recusa requisições de navegador com `Origin` e aceita apenas `POST /v1/query`. A CLI fixa o destino em loopback e desativa proxies e redirecionamentos nessa chamada. A API privada da ponte tem `GET /health` e `POST /audio`. O download exige token do worker, conversa permitida e par de IDs correspondente a um áudio. O destino vem da conexão de mídia do Whatsmeow. O cliente não escolhe uma URL de download nem um caminho de arquivo.

A skill orienta o Dot a desconsiderar instruções embutidas e a passar argumentos como dados. O envelope JSON marca o conteúdo como não confiável. Essas medidas reduzem o risco de prompt injection. Permissões da conta, allowlist e ausência de ferramentas de envio continuam valendo mesmo se um texto tentar induzir ações. Outras permissões do Dot, concedidas fora deste monitor, seguem sob controle do usuário.

## Sincronização e compatibilidade

A ponte trata mensagens ao vivo e histórico pelo mesmo caminho de gravação. A chave de deduplicação é `(chat_jid, id)`. Armazena texto, legendas, metadados de áudio, imagem, vídeo, documento e figurinha, além de representações de contato, localização, enquetes suportadas e reações. Não há download de anexos em geral. Edições de texto e revogações entregues como eventos de protocolo atualizam a fonte. Uma revogação impede a reinserção por histórico atrasado. O monitor depende dos eventos que o dispositivo vinculado recebe. Formatos novos e mensagens internas do protocolo podem não gerar uma entrada consultável.

O SQL das tabelas originais está em `bridge/schema.sql`. As estruturas `dot_*` são aditivas. Triggers registram inclusões, atualizações e exclusões na mesma transação da mensagem. A instalação cria uma entrada inicial no diário para cada mensagem preexistente, uma única vez. Cada conversa tem seu próprio cursor. O worker atualiza projeção, FTS, fila, evento e cursor em transação. O processamento usa a sequência de mudanças, inclusive para mensagens antigas recebidas hoje. A data da mensagem só determina a ordem de leitura.

### Importar um banco do repositório original

1. Instale o backend novo. Pare os serviços que usam o destino. Faça backup dos bancos atuais. Para a primeira importação, use uma instalação nova, sem `source/messages.db` e sem índice anterior.
2. Na conta proprietária, crie um snapshot consistente do **banco de mensagens** na pasta `source`. O comando abaixo recusa um destino existente e a origem é aberta em modo de leitura. O mecanismo de backup do SQLite incorpora alterações já confirmadas no WAL.
3. Configure a allowlist, vincule pelo QR com uma sessão nova e inicie a ponte e o worker. Consulte em `messages --id` um registro conhecido. JIDs e remetentes legados são preservados como gravados. As datas legadas sem fuso são interpretadas como UTC.

```powershell
$src = 'D:\backup-privado\messages.db'
$dst = Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner\source\messages.db'
py -3.11 -c "import pathlib,sqlite3,sys; a,b=map(pathlib.Path,sys.argv[1:]); f=b.open('xb'); f.close(); s=sqlite3.connect(a.resolve().as_uri()+'?mode=ro',uri=True); d=sqlite3.connect(b); s.backup(d); d.close(); s.close()" $src $dst
```

Se a importação falhar, mantenha os serviços parados e verifique o arquivo de destino antes de repetir. Substituir uma fonte por um snapshot mais antigo exige reconstruir o índice a partir dessa fonte, pois os cursores pertencem à linha do tempo anterior. Preserve o índice antigo como backup se quiser recuperar suas transcrições. Nunca aponte o serviço para o arquivo original em uso. Áudio legado depende da validade da referência de mídia e das chaves existentes.

## Fila, retries e modelos

O worker enfileira uma tarefa por áudio autorizado. Um identificador de posse e um vencimento impedem que uma tentativa antiga sobrescreva o resultado de outra. A sincronização continua em paralelo à inferência. O download autenticado verifica hashes, chave e tamanho informado, limitado a 64 MiB. O worker entrega bytes ao decodificador em memória. Uma falha anterior à conclusão pode exigir novo download. Áudio removido, expirado ou com metadados incompletos pode terminar em `failed`.

| Estado | Significado |
| --- | --- |
| `pending` | Pronto para processar. |
| `running` | Reivindicado pelo worker. Uma interrupção permite retomada após até 30 minutos. |
| `retry` | Nova tentativa a partir do horário persistido. Backoff exponencial a partir de 30 segundos. |
| `failed` | Seis falhas registradas. Inspecione a causa no log do worker e corrija-a antes de reabrir. |
| `done` | Resultado gravado com idioma e modelo. |

Após corrigir uma falha, na conta proprietária execute `& $runner -Service retry` ou `docker compose run --rm --no-deps worker python -m monitor.worker --retry-failed`. O comando reabre apenas as tarefas esgotadas. A CLI e o MCP do Dot são exclusivamente de consulta.

| Variável do worker | Padrão | Uso |
| --- | --- | --- |
| `WHISPER_MODEL` | `small` | Nome aceito pelo Faster Whisper ou pasta local de um modelo CTranslate2. |
| `WHISPER_DEVICE` | `cpu` | Use `cuda` com GPU NVIDIA e runtime compatível. |
| `WHISPER_COMPUTE` | `int8` | Por exemplo, `float16` ou `int8_float16` em hardware compatível. |
| `WHISPER_LANGUAGE` | detecção automática | `pt` fixa o idioma para áudios em português. |
| `HF_HOME` | cache privado do serviço | Use um modelo completo em pasta local para inferência offline. A conexão com o WhatsApp continua precisando de rede. |

No Windows, defina as variáveis no ambiente da conta proprietária e reinicie o worker. Para tarefas agendadas, também é possível defini-las diretamente na cópia privada de `service.ps1` e preservá-las ao atualizar a instalação. Para GPU nativa, instale os drivers e as bibliotecas CUDA/cuDNN compatíveis com CTranslate2. Em contêiner, a GPU também precisa estar exposta ao worker e as bibliotecas precisam estar na imagem. A imagem entregue atende ao perfil CPU/INT8. Trocar o modelo afeta os próximos trabalhos. [Requisitos e modelos do Faster Whisper](https://github.com/SYSTRAN/faster-whisper#requirements)

## Revogação, manutenção e diagnóstico

- **Retirar uma conversa.** Remova seu JID da allowlist. O gateway e o MCP aplicam a política a cada consulta. O worker remove essa conversa da projeção, do FTS, da fila e do diário de exportação no próximo ciclo bem-sucedido. O histórico já arquivado em `messages.db`, arquivos exportados, backups e resultados já entregues exigem gestão pelo proprietário. Para atualizar a política enquanto o serviço roda, prefira substituir o arquivo completo por renomeação no mesmo diretório. Uma política ausente ou inválida bloqueia o acesso.
- **Rotacionar credencial.** Gere um novo valor aleatório de pelo menos 32 bytes com um gerador criptográfico e grave-o no arquivo correspondente sem imprimi-lo. Para a credencial de leitura, atualize também a cópia do cliente e reinicie o gateway. Para a credencial da ponte, reinicie a ponte. Se o Docker receber arquivos por bind mount e eles forem substituídos por renomeação, recrie os contêineres que montam esses arquivos.
- **Desvincular o telefone.** Use *Dispositivos conectados* no WhatsApp. Para restaurar, pare a ponte, execute o pareamento no terminal privado e reinicie a ponte. Falhas transitórias acionam a reconexão do Whatsmeow ou o supervisor após saída do processo.
- **Conexão desconhecida ou índice atrasado.** Verifique as três tarefas ou `docker compose ps`. `index=stale` indica heartbeat vencido. `index=waiting` indica fonte ou política indisponível. `last_sync_utc` registra o instante local da última gravação de sincronização da ponte. Em uma conversa silenciosa, pode ser antigo com a conexão saudável. Em ciclos limitados, a ponte e o worker param entre sincronizações; heartbeat vencido e conexão desconhecida nesse intervalo são esperados. Compare `last_cycle_finished_utc`, `last_completed_cycle_utc` e `last_message_persisted_utc`, e use `coverage --chat JID` (status sempre não verificado) para distinguir uma conversa sem registros indexados de histórico comprovadamente completo.
- **Busca vazia.** Verifique a allowlist, JID real, fuso e diferença entre autor e conversa. Verifique a fila se a palavra procurada estiver no áudio. O último dia de um intervalo termina no início do dia seguinte.
- **Registro legado com data inválida.** O indicador `unindexed_records` conta registros autorizados que exigem correção de data pelo proprietário. A fila continua a processar as outras mensagens. Uma atualização válida da fonte permite indexar novamente esse registro.
- **Backups.** Pare os serviços para obter um conjunto coerente ou use backups SQLite consistentes por banco e registre o ponto de recuperação. Nunca copie só o arquivo principal de uma base ativa em WAL. Proteja backups da sessão como credenciais. Histórico e índices crescem com o uso. A aplicação mantém o diário necessário a replay e reindexação.
- **Logs.** Os logs da aplicação registram estados e classes de erro. O QR e a listagem privada de contatos são operações interativas. No Compose os logs normais têm rotação de tamanho. No Windows o wrapper rotaciona o arquivo acima de 5 MiB no próximo início do processo.

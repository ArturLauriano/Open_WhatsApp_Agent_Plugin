# Envio de uma mensagem aprovada

Recurso opcional da instalação Linux/nuvem ou Windows nativa operada pelo proprietário. A consulta, o gateway e as rotinas de resumo continuam sem acesso a envio. Não exponha a execução do proprietário, o diretório de sessão nem o modo de envio a integrações de terceiros.

1. O Dot prepara um rascunho. O dono vê o texto integral e confirma o número exato ou o grupo exato (nome atual e referência do grupo) em uma conversa privada com seu Dot. Mensagens recebidas no WhatsApp não são consentimento. Alterações exigem nova aprovação.
2. Com o executável da ponte atualizado, rode o modo do operador passando por **stdin** um único objeto JSON com os campos `approval_id` (ID real da aprovação), `phone` (somente os dígitos internacionais do destinatário) e `text` (o texto exato aprovado). Para um grupo, substitua `phone` por `group` (ID completo terminado em `@g.us`) e `group_name` (título atual exato). Nunca passe os dois destinos. Não coloque o texto em argumentos de shell, logs ou no Git. Por exemplo, a sintaxe geral é `bash cloud/run.sh send-approved < entrada-privada.json`; prefira stdin em memória. Respeite as regras para dados sensíveis na escolha do canal e destinatário.
3. O modo exige sessão já vinculada, usa a mesma trava das consultas em lote, exige correspondência única no WhatsApp e registra a aprovação de uso único **antes** da tentativa de envio. O diário privado contém identificadores, estado, horário e hash, não o texto nem o número. A confirmação do servidor não é prova de leitura. Número não confirmado, sessão offline ou trava indisponível não disparam envio.
4. Se o resultado for incerto depois da tentativa, verifique a conversa. Nunca reexecute com outro ID para contornar o registro. Não adicione menções automáticas e não faça disparos pelo recurso.

O ID de aprovação é uma trilha de auditoria e uma proteção contra duplicação; o operador autorizado deve verificar o consentimento no chat antes de executar. Não há API HTTP de envio nem mudança na lista de leitura. Para retirar o envio, remova o acesso ao modo de operador; preservam-se a sessão de leitura e os registros já criados.

Para confirmar um grupo sem enviar, passe seu ID pela entrada padrão de `bash cloud/run.sh verify-group`. Descubra o ID pela CLI de leitura, dentro da lista autorizada. A ponte verifica a lista, o título atual, a participação da conta vinculada e se ela pode postar. Antes do envio, repete essas verificações. Não inclua dados de clientes em grupos sem confirmar que a audiência está autorizada.

Para PDF, outro documento ou foto, siga o mesmo fluxo de aprovação e consulte [Anexos sob demanda](anexos.md).


## Windows nativo

Atualize a ponte e o script de serviço reinstalando no mesmo diretório privado
do proprietário, com as tarefas de serviço temporariamente paradas. Isso mantém
a sessão vinculada, a lista de conversas autorizadas e o diário de envios.
Reinicie a tarefa sob demanda após atualizar. Execute o
envio somente na conta do proprietário, **não** na conta do agente de leitura.

No **Prompt de Comando (cmd.exe)**, redirecione a entrada de um arquivo privado
UTF-8 sem BOM. O payload é o mesmo do Linux. Não use o operador `<` diretamente
no PowerShell; ele não é um redirecionamento válido lá.

```cmd
powershell.exe -NoProfile -File "%LOCALAPPDATA%\WhatsAppDotMonitorOwner\app\service.ps1" -Service send-approved < "entrada-privada.json"
```

`verify-group` usa o mesmo redirecionamento, com o ID do grupo em texto simples.
`verify-recipient` lê o número do arquivo privado apontado por
`WDM_PAIR_PHONE_FILE`. Nenhum desses modos envia mensagem.

O Windows nativo aceita texto e anexos aprovados. Para anexos, prepare a cópia
na [pasta privada de staging](anexos.md#enviar-um-anexo) antes de solicitar a
aprovação. No Windows, o envio não inicia se outra ponte estiver usando a
mesma instalação. No modo sob demanda, aguarde o término da sincronização; no
modo contínuo, pare temporariamente o serviço da ponte antes do envio.

## Confirmação do servidor, entrega e recuperação de criptografia

O resultado de `send-approved` continua retornando `accepted_by_whatsapp`
quando o servidor confirma a operação. Isso não é prova de entrega, muito menos
leitura. A ponte aguarda brevemente recibos adicionais e inclui um objeto
`delivery` no resultado. Se não houver confirmação, o envio continua pendente;
**não repita o envio**. Consulte depois o ID de aprovação original, inclusive
com a ponte desconectada:

```bash
printf '%s\n' 'Synthetic_approval_001' | bash cloud/run.sh send-status
```

No Windows nativo, use `-Service send-status` e redirecione um arquivo UTF-8 com
apenas o ID da aprovação pelo cmd.exe. Esse comando é exclusivo do operador,
não conecta ao WhatsApp e não lê a conversa. Consulte depois de uma
sincronização normal para incorporar recibos posteriores.

- `status`: aceite do servidor ou reserva de tentativa com resultado incerto;
  um recibo posterior pode confirmar entrega mesmo sem ACK registrado.
- `delivery.delivery_state`: `pending` ou `unknown` quando faltam evidências;
  `delivered` ou `read` quando o destinatário confirmado emite o recibo.
  `group_receipts_observed` significa recibos observados de participantes do
  grupo na audiência original; os totais são parciais, nunca prova de que
  todos os participantes receberam/leram. Recibos dos seus outros aparelhos
  não confirmam entrega ao destinatário.
- `delivery.retry_payload_available` e contadores de pedidos de recuperação
  informam disponibilidade e tentativas autorizadas pelo protocolo, não
  sucesso de reentrega. A ausência de recibo não prova falha; configurações
  de privacidade e dispositivos offline podem limitar esses sinais.

Para **mensagens diretas aprovadas**, a ponte atende apenas solicitações reais
`retry` do protocolo WhatsApp, para o destinatário PN/LID verificado ou um
outro aparelho da própria conta, com o mesmo identificador e protobuf original.
São permitidos no máximo cinco pedidos de cada tipo em até 24 horas, inclusive
após reiniciar a ponte. Não há chamada automática a `SendMessage`, novo ID,
reaproveitamento de aprovação ou recuperação para outras conversas. Grupos
recebem somente monitoramento de recibos; a reentrega fica desabilitada até
haver validação segura de participação atual.

O material necessário fica exclusivamente em `outbound/retry-cache`, cifrado
com AES-GCM e chave local protegida por permissões do proprietário. A chave e os
arquivos têm o mesmo limite de confiança do estado privado do operador; isso
não protege contra alguém com pleno acesso à conta/host. Não publique, copie
para o cliente de leitura nem inclua esse diretório em backups públicos. O
cache fica inutilizável após 24 horas e é removido nas próximas inicializações
ou durante a execução, sem apagar os marcadores de aprovação ou os totais de
recibos. Enquanto a ponte estiver parada, a limpeza física espera o próximo
ciclo. Exclusão, limpeza de conversa, revogação ou edição do original
observadas pela ponte invalidam a recuperação do payload antigo. Uma exclusão
que o WhatsApp não entregue a esse dispositivo não pode ser detectada.
O diário de aprovação/entrega persiste somente identificadores, hash, estado,
horário e contagens, sem texto, nome de arquivo ou número do destinatário.

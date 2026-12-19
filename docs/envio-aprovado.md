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

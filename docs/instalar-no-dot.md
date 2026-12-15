# Instalar com seu agente

Cada pessoa usa seu próprio agente, seu próprio WhatsApp e uma instalação isolada. Não é um conector oficial do WhatsApp ou um app da loja do ChatGPT. Mudanças no WhatsApp podem afetar o vínculo. O agente precisa ter acesso a um terminal no computador escolhido para instalar e usar a CLI. A instalação não dá acesso ao WhatsApp de quem mantém o repositório.

## 1. Cole este prompt no seu agente

Cole o link do repositório com este pedido. Nunca mande senhas ou tokens no chat.

> Use o link deste repositório para instalar o monitor. Me pergunte se prefiro instalar no meu PC ou no seu computador e confirme se a opção escolhida tem terminal e armazenamento persistente. Siga a rota do README e, se você for um Dot, leia skills/whatsapp-dot-monitor/SKILL.md. Outros agentes podem executar os mesmos comandos sem instalar a skill. Use uma pasta privada persistente só minha para o estado, separada do código. Comece sem conversas autorizadas, peça meu número com DDI só na hora de vincular e me passe o código no nosso chat privado para eu confirmar no meu celular. Depois, abra para mim o painel de seleção: nenhum contato ou grupo vem marcado. Deixe-me ajustar e salvar. Se o navegador não conseguir abrir o painel local, me peça aprovação antes de enviar o painel offline. Só depois de eu salvar a seleção, sincronize e faça um primeiro resumo de teste. Use só a CLI do projeto para acessar o WhatsApp; não envie mensagens durante a instalação e o teste, nem crie agendamentos. Se você não conseguir executar comandos no ambiente escolhido, me diga se você aceita MCP remoto; não mude o ambiente sem me perguntar.

Se preferir rodar no seu próprio Windows, diga isso no prompt e peça para o agente seguir a [instalação no Windows](../README.md#instalação-local-no-windows). Nesse caminho o vínculo usa QR e o PC precisa estar disponível quando o Dot for consultar.

## 2. O que você confirma

1. **Ambiente e vínculo:** o agente instala o projeto, valida a instalação e pede seu número em privado. Em **WhatsApp → Dispositivos conectados → Conectar dispositivo**, escolha a opção de conectar com número de telefone e digite o código temporário no celular. O nome da opção varia por versão. Não encaminhe esse código a ninguém.
2. **Conversas:** o agente abre o painel. Na primeira vez, todos os contatos e grupos ficam desmarcados. Você pode desmarcar todos os contatos de uma vez, buscar pelo nome ou marcar grupos específicos. Nada é liberado antes de salvar. Se o navegador do agente não alcançar o painel, o agente pede autorização para enviar uma cópia offline com nomes de contatos e grupos, só no seu chat privado. Abra o arquivo no navegador, baixe a seleção e devolva apenas o JSON. O modo de vínculo inicial não grava conteúdo de mensagens.
3. **Teste:** depois de autorizar, o agente sincroniza, confirma se o ciclo concluiu e faz um resumo curto. Um vínculo novo só recebe o histórico que o WhatsApp decidir entregar. Algumas mensagens anteriores ao vínculo podem não aparecer. O teste não agenda próximos resumos.

## 3. Depois do teste

Se quiser receber resumos recorrentes, diga a frequência, fuso horário, prioridades e em qual conversa quer receber. O agente deve usar o mesmo ambiente e a mesma instalação, sem abrir um novo vínculo. Para revogar o acesso, desconecte **aquele dispositivo** pelo seu WhatsApp. Isso impede novas sincronizações; o histórico já baixado só é removido quando você também apaga o estado privado da instalação.

Um clone leva o código e a documentação, não a sessão, as mensagens, as transcrições nem a lista de conversas.

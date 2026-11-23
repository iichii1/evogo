# Ensaio de resposta rápida — 23/11/2026

O teste do proprietário pelo Manager retornou HTTP 200 às 09:40. Os recibos no trecho anexado correspondiam a outras mensagens. O destinatário confirmou que a mensagem do teste não apareceu.

O ensaio controlado usou as duas instâncias de teste já pareadas. Foram enviadas duas mensagens para o mesmo destinatário.

| Mensagem | Resposta da EvoGo | Resultado no destinatário |
| --- | --- | --- |
| Texto de controle | HTTP 200 | Recebido no celular e no Whatsflow. |
| Uma resposta rápida | HTTP 200. O retorno incluiu `InteractiveMessage` no nível principal, com `quick_reply` e o ID definido no envio. | Ausente no celular e no Whatsflow. |

A atualização anterior já estava em uso e a falha de entrega continuava para resposta rápida. O commit `c356ebc` inclui os atributos de `biz` e o nó `quality_control` para esse tipo. A regressão falhou antes do ajuste e passou depois. [Formato verificado pelo autor da proposta da whatsmeow](https://github.com/tulir/whatsmeow/pull/1235).

## Repetição com `c356ebc`

A EvoGo local foi executada com PostgreSQL separado e licença ativa. A origem foi pareada como uma das duas contas de teste. O texto de controle e a resposta rápida retornaram HTTP 200. O Whatsflow registrou as duas mensagens como recebidas no destinatário, incluindo a opção da resposta rápida. O proprietário confirmou que o botão apareceu no WhatsApp do destinatário.

O retorno do toque ainda não foi observado no log da EvoGo local nem no histórico da conta remetente.

## Respostas múltiplas e botão de URL

Na mesma EvoGo local, três envios de `/send/button` retornaram HTTP 200 e o conteúdo de cada resposta da API trouxe os rótulos e os parâmetros esperados.

| Variante | Registro no destinatário | Recibo na EvoGo |
| --- | --- | --- |
| Duas respostas rápidas | Mensagem recebida com os dois rótulos na ordem enviada. | Recebido. |
| Três respostas rápidas | Mensagem recebida com os três rótulos na ordem enviada. | Recebido. |
| Botão de URL | Sem registro da mensagem no destinatário durante o ensaio. | Ausente durante o ensaio. |

A exibição no aparelho e o retorno dos toques continuam pendentes para estas três variantes. O botão de URL foi ensaiado individualmente.

## Botão WebView

Na EvoGo local com licença ativa, foi enviada uma mensagem com `openInWhatsApp: true` e um botão **Abrir página de teste**, para `https://example.com/`. A API retornou HTTP 200 com um único `cta_url` e os parâmetros de WebView. O identificador da mensagem coincidiu com o recibo recebido pela EvoGo e com o registro de entrada do destinatário no Whatsflow. O proprietário confirmou que o botão abriu a página dentro do WhatsApp no celular. No computador, o mesmo botão abriu a página em outra aba.

No mesmo ensaio, uma URL HTTP e a combinação de WebView com outro botão retornaram HTTP 400 antes de enviar qualquer mensagem. O Swagger servido pela EvoGo local contém o novo campo e o exemplo de uso.

## Botão Pix

Na mesma EvoGo local, um botão Pix foi enviado sozinho com uma chave aleatória fictícia. A API retornou HTTP 200 com `payment_info` dentro de `DocumentWithCaptionMessage`, em BRL e com o tipo de chave `EVP`. O envio ficou sem recibo correspondente e sem registro de entrada no Whatsflow do destinatário durante o ensaio. Um texto de controle enviado entre as mesmas contas retornou HTTP 200, recebeu recibo e constou como recebido. O proprietário confirmou que apenas o texto de controle apareceu no WhatsApp do destinatário.

Os testes focados da EvoGo para montagem do Pix e combinações inválidas passaram. O Whatsflow passou nos testes focados de composição e leitura do cartão Pix.

### Repetição após a correção

O Pix passou a usar o `InteractiveMessage` principal com `payment_info` e o nó `biz` próprio do fluxo. A nova mensagem retornou HTTP 200, teve recibo correspondente e foi registrada no destinatário como Pix com o tipo e a chave de teste esperados. O proprietário enviou uma captura do WhatsApp no celular mostrando o cartão do ensaio com a ação **Copiar chave Pix** e informou que o envio direto pela EvoGo funcionou. O ensaio usou uma chave fictícia e se limitou ao compartilhamento da chave. [Referência do formato](https://github.com/marcosenz0/chatwoot-whatsmeow/pull/13/files).

# Ensaio de resposta rápida — 23/11/2026

O teste do proprietário pelo Manager retornou HTTP 200 às 09:40. Os recibos no trecho anexado correspondiam a outras mensagens. O destinatário confirmou que a mensagem do teste não apareceu.

O ensaio controlado usou as duas instâncias de teste já pareadas. Foram enviadas duas mensagens para o mesmo destinatário.

| Mensagem | Resposta da EvoGo | Resultado no destinatário |
| --- | --- | --- |
| Texto de controle | HTTP 200 | Recebido no celular e no Whatsflow. |
| Uma resposta rápida | HTTP 200. O retorno incluiu `InteractiveMessage` no nível principal, com `quick_reply` e o ID definido no envio. | Ausente no celular e no Whatsflow. |

A atualização anterior já estava em uso e a falha de entrega continuava para resposta rápida. O ajuste seguinte inclui os atributos de `biz` e o nó `quality_control` para esse tipo. A regressão falhou antes do ajuste e passou depois. A entrega e o toque com essa revisão ainda precisam de confirmação no aparelho. [Formato verificado pelo autor da proposta da whatsmeow](https://github.com/tulir/whatsmeow/pull/1235).

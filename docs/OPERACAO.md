# Operação: saúde, métricas e logs

Endpoints e cuidados para quem opera o servidor. Contexto do que foi feito e do que falta: [PROGRESSO.md](PROGRESSO.md).

## Saúde

| Rota | Autenticação | Para que serve |
|---|---|---|
| `GET /server/ok` | nenhuma | **Liveness.** Responde 200 se o processo está de pé. Não consulta nada. |
| `GET /health` | nenhuma | **Readiness.** Confere se os bancos respondem e conta os clientes do WhatsApp. |

Exemplo de `GET /health`:

```json
{
  "status": "ok",
  "checks": {
    "database":     { "status": "up", "latencyMs": 2 },
    "authDatabase": { "status": "up", "latencyMs": 1 }
  },
  "clients": { "total": 3, "connected": 2, "loggedIn": 2 }
}
```

- `database` é o banco de usuários e instâncias; `authDatabase` aparece só com `POSTGRES_AUTH_DB` (no SQLite não há esse banco).
- Se um banco não responde em 3 segundos, o status vira `unavailable` e a resposta é **503**. O corpo diz só `ping failed`; o motivo detalhado fica no log do servidor, porque o endpoint é público.
- `clients` conta o que está em memória. Instância desconectada **não** deixa o servidor `unavailable`: ela pode estar desconectada de propósito. Quem quer alertar sobre isso usa as métricas.
- O gate de licença deixa `/health` passar mesmo sem licença ativa. Assim um orquestrador não reinicia um processo saudável só porque falta ativar a licença.

Em Docker Compose / Swarm:

```yaml
healthcheck:
  test: ["CMD", "wget", "-q", "--spider", "http://localhost:4000/health"]
  interval: 30s
  timeout: 5s
  retries: 3
```

## Métricas

`GET /metrics`, no formato de texto do Prometheus. Exige a chave global no header `apikey` (as métricas mostram a carga do servidor e não devem ficar públicas). Sem licença ativa, o gate de licença responde 503 (`LICENSE_REQUIRED`) antes de conferir a chave; com a licença ativa, chave ausente ou errada dá 401.

```bash
curl -H "apikey: $GLOBAL_API_KEY" http://localhost:4000/metrics
```

| Métrica | Tipo | O que mostra |
|---|---|---|
| `evogo_clients` | gauge | Clientes do WhatsApp em memória |
| `evogo_clients_connected` | gauge | Os que estão com o websocket conectado |
| `evogo_clients_logged_in` | gauge | Os que estão com a conta logada |
| `evogo_instance_reconnects_total` | counter | Reconexões iniciadas (automáticas ou pela API) |
| `evogo_instance_disconnects_total` | counter | Quedas inesperadas de conexão |
| `evogo_webhook_delivered_total` | counter | Webhooks entregues (2xx) |
| `evogo_webhook_attempt_failures_total` | counter | Tentativas de webhook que falharam (o evento continua na fila e é tentado de novo) |
| `evogo_webhook_given_up_total` | counter | Webhooks recusados pelo receptor (4xx) e descartados depois de 3 tentativas; com `WEBHOOK_OUTBOX_ENABLED=false`, os descartados depois das 5 tentativas |
| `evogo_webhook_dropped_total{reason}` | counter | Webhooks tirados da fila sem entrega, por motivo: `max_age`, `max_events` e `max_bytes` (os limites da fila), `transient` (presença que não saiu na hora) e `instance_gone` (a instância foi apagada) |
| `evogo_webhook_persist_failures_total` | counter | Webhooks que o banco não gravou e ficaram só na memória |
| `evogo_webhook_pending` | gauge | Webhooks guardados esperando entrega |
| `evogo_webhook_pending_bytes` | gauge | Tamanho dos corpos guardados |
| `evogo_webhook_oldest_pending_seconds` | gauge | Idade do webhook mais antigo esperando entrega |
| `evogo_send_queue_waiting` | gauge | Mensagens esperando a vez na fila de envio agora |
| `evogo_send_queue_delayed_total` | counter | Mensagens que esperaram a vez |
| `evogo_send_queue_wait_milliseconds_total` | counter | Tempo total esperado na fila |
| `evogo_send_queue_rejected_full_total` | counter | Recusadas porque a fila da instância estava cheia |
| `evogo_send_queue_rejected_timeout_total` | counter | Recusadas porque a vez passaria do tempo máximo |
| `evogo_db_open_connections{pool}` | gauge | Conexões abertas de cada pool (`database`, `authDatabase`) |
| `evogo_db_in_use_connections{pool}` | gauge | Conexões em uso |
| `evogo_db_idle_connections{pool}` | gauge | Conexões ociosas |
| `evogo_db_max_open_connections{pool}` | gauge | Limite do pool |
| `evogo_db_wait_count_total{pool}` | counter | Vezes que se esperou por uma conexão |
| `evogo_db_wait_seconds_total{pool}` | counter | Tempo esperando por uma conexão |

O que vigiar (foram os defeitos que só apareceram tarde no upstream):

- **Vazamento de pool:** `evogo_db_open_connections` crescendo a cada reconexão e nunca voltando; ou `evogo_db_open_connections` encostado em `evogo_db_max_open_connections` com `evogo_db_wait_count_total` subindo.
- **Loop de reconexão:** `rate(evogo_instance_disconnects_total[5m])` e `rate(evogo_instance_reconnects_total[5m])` altos e constantes.
- **Instâncias fora:** `evogo_clients - evogo_clients_connected` diferente de zero por muito tempo.
- **Receptor de webhook com problema:** `evogo_webhook_pending` e `evogo_webhook_oldest_pending_seconds` crescendo, com `rate(evogo_webhook_attempt_failures_total[5m])` subindo. Os eventos ficam guardados; perdidos são os que aparecem em `evogo_webhook_dropped_total` e `evogo_webhook_given_up_total`.
- **Fila do webhook sem banco:** `evogo_webhook_persist_failures_total` subindo; esses eventos se perdem se o servidor reiniciar.

Os contadores zeram quando o processo reinicia (comportamento normal de contador do Prometheus, que `rate()` já trata). O pool do `sqlstore` do whatsmeow com PostgreSQL é o mesmo `authDatabase`. Com SQLite o whatsmeow abre o próprio pool e ele não aparece aqui.

## Fila de envio

Disparar muitas mensagens seguidas por uma conta é o caminho mais curto para o erro 463 e para a conta restrita (#236, #50). O servidor não tinha freio: quem envia em lote precisava se controlar do lado de fora. A fila de envio espaça as mensagens **de cada instância**, com intervalo aleatório entre um mínimo e um máximo (intervalo fixo é fácil de reconhecer como automação).

**Vem desligada.** Ligar é decisão de quem opera o servidor:

| Variável | Padrão | O que faz |
|---|---|---|
| `SEND_QUEUE_MIN_INTERVAL_MS` | `0` | Menor intervalo entre duas mensagens da mesma instância. **Zero desliga a fila.** |
| `SEND_QUEUE_MAX_INTERVAL_MS` | `0` | Maior intervalo. O de cada mensagem é sorteado entre o mínimo e este valor. Abaixo do mínimo, vale o mínimo. |
| `SEND_QUEUE_MAX_PENDING` | `100` | Quantas mensagens podem esperar a vez por instância. `0` = sem limite. |
| `SEND_QUEUE_MAX_WAIT_SECONDS` | `50` | Quanto uma mensagem espera, no máximo, pela vez. `0` = sem limite. |

Como funciona:

- Cada mensagem reserva o próximo horário livre da sua instância e espera por ele. A primeira sai na hora; quem chega depois sai depois, na ordem. Instâncias diferentes não se atrapalham.
- A requisição HTTP **fica aberta** até a mensagem sair, e a resposta é a mesma de sempre (com o ID da mensagem). Nenhum formato de resposta muda.
- Se a fila da instância já está cheia (`SEND_QUEUE_MAX_PENDING`) ou a vez só chegaria depois de `SEND_QUEUE_MAX_WAIT_SECONDS`, a API responde **429** na hora, com o cabeçalho `Retry-After` (segundos) e `retryAfter` no corpo. Sem isso, o cliente ficaria com a requisição pendurada até o próprio tempo limite e tentaria de novo, piorando a fila. Quem envia em lote deve tratar o 429 esperando o `Retry-After`.
- **Deixe `SEND_QUEUE_MAX_WAIT_SECONDS` abaixo do tempo limite de quem chama a API.** Por exemplo, o Whatsflow limita cada envio a 60 segundos de HTTP; os 50 segundos padrão deixam folga.
- Vale para as rotas `/send/*` que escrevem a um contato, grupo ou canal. Fora da fila: Status (`/send/status/*`), votos de enquete, reações, edição, exclusão e marcar como lido.
- A fila é em memória: reiniciar o servidor descarta o que está esperando (as requisições HTTP em espera caem junto).
- Exemplo: `SEND_QUEUE_MIN_INTERVAL_MS=4000`, `SEND_QUEUE_MAX_INTERVAL_MS=9000` envia uma mensagem a cada 4 a 9 segundos por instância, no máximo cerca de 8 a 15 por minuto. **Não há valor "seguro" garantido**: o WhatsApp decide o que é abuso, e o ritmo ideal depende da idade da conta, do conteúdo e de quantos contatos já falaram com ela.

## Fila do webhook

Antes cada webhook tinha cinco tentativas, com 30 segundos entre elas, e era descartado depois: uma queda do receptor de mais de uns dois minutos, ou uma reinicialização da EvoGo no meio das tentativas, perdia os eventos do intervalo. Agora cada evento é gravado na tabela `webhook_outbox`, no mesmo PostgreSQL das instâncias, antes da primeira tentativa, e só sai de lá quando o receptor responde 2xx.

**Vem ligada.** Os limites valem para cada fila (instância e URL):

| Variável | Padrão | O que faz |
|---|---|---|
| `WEBHOOK_OUTBOX_ENABLED` | `true` | `false` volta à entrega só em memória, com 5 tentativas e 30 segundos entre elas. |
| `WEBHOOK_OUTBOX_MAX_AGE_HOURS` | `72` | Idade máxima de um evento guardado; mais velho que isso, sai sem entrega. |
| `WEBHOOK_OUTBOX_MAX_EVENTS` | `50000` | Quantos eventos a fila guarda, no máximo. |
| `WEBHOOK_OUTBOX_MAX_MB` | `256` | Quantos megabytes de corpos a fila guarda, no máximo. |

Passando de um limite, saem os eventos mais antigos (`evogo_webhook_dropped_total`, com o motivo, e uma linha de erro no log da instância). Valor inválido ou zero usa o padrão.

Como funciona:

- Cada instância tem uma fila por URL (o webhook global e o da instância são filas separadas), com um trabalhador só: os eventos saem um de cada vez, na ordem em que o WhatsApp os produziu. Um evento que falha segura os seguintes da mesma fila, nunca os das outras instâncias.
- Depois de uma falha passageira (sem resposta, 5xx, 408, 425 ou 429), a espera dobra de 1 segundo até 1 minuto e respeita o `Retry-After` do receptor, até 1 minuto. Cada tentativa tem 60 segundos de limite.
- Os outros 4xx são recusa do próprio evento: ele é tentado 3 vezes e descartado (`evogo_webhook_given_up_total`), para não travar a fila.
- Presença (`PRESENCE` e `CHAT_PRESENCE`, como "digitando") não é guardada nem repetida: tem uma tentativa e, com a fila travada, sai na hora (`reason="transient"`). Reenviada depois de uma queda, apareceria como atual.
- Na inicialização, o que ficou na tabela é retomado antes dos eventos novos. Se o banco falhar ao apagar um evento já entregue, ele é entregue de novo na próxima inicialização: o receptor precisa ignorar repetições (o Whatsflow ignora).
- Se o banco não grava, o evento segue só na memória (`evogo_webhook_persist_failures_total` e um aviso no log a cada minuto) e se perde se o servidor reiniciar.
- Até 128 corpos por fila ficam na memória; numa fila maior, os outros são lidos do banco na vez de cada um.
- **Disco no pior caso:** `WEBHOOK_OUTBOX_MAX_MB` por fila. Com o padrão e N instâncias com o receptor fora do ar, até N × 256 MB na tabela (o dobro se houver também `WEBHOOK_URL` global fora do ar). Ajuste o limite ao disco do servidor.

### Assinatura do webhook

O corpo do webhook não leva mais o token da instância (`instanceToken`); o resto do JSON é o mesmo, com `instanceId` e `instanceName`. Cada tentativa de entrega (a primeira e cada repetição, também as que saem da fila depois de uma queda) é assinada na hora do envio:

| Cabeçalho | Valor |
|---|---|
| `X-Evogo-Timestamp` | Os segundos Unix do envio, em decimal |
| `X-Evogo-Signature` | `v1=` e o HMAC-SHA256, em hexadecimal minúsculo, de `<timestamp>.<corpo>`, com o token da instância (os bytes UTF-8) como chave |

- A mensagem assinada usa o corpo bruto, byte a byte, como chegou: confira a assinatura antes de interpretar o JSON.
- O token é lido do banco a cada tentativa: depois de trocar o token de uma instância, a tentativa seguinte já sai assinada com o novo. A fila guarda o corpo sem o token, e nem o token nem a assinatura vão para o log.
- Instância apagada: o que ela tinha na fila sai sem entrega (`reason="instance_gone"`). Se o banco não responde, o evento espera; nunca sai sem assinatura.
- O receptor deve recusar um timestamp velho (o Whatsflow aceita até 5 minutos de diferença): o relógio do servidor precisa estar certo. Assinatura inválida deve receber 401, que a fila trata como recusa (3 tentativas e descarte).
- RabbitMQ, NATS e WebSocket não mudam: o corpo deles continua com `instanceToken`.
- **Compatibilidade:** um receptor que conferia o `instanceToken` do corpo passa a recusar os eventos. Atualize o receptor antes da EvoGo, ou junto (o Whatsflow já confere a assinatura).
- Vetor de teste: token `test-token`, timestamp `1700000000` e corpo `{"a":1}` (7 bytes) dão `v1=a9777196feb3bbf3a7f19f19b4dadb894610fe5dd00e410ff5aa66b1ff42d3d6`.

## Logs

- Cada instância grava em `LOG_DIRECTORY/<instanceId>/instance.log`; `GET /instance/logs/:instanceId?level=ERROR` (chave global) lê o arquivo.
- **Segredos não vão para o log.** Token de instância e chave global não são gravados, e a URL de um webhook aparece só como `esquema://host/…` (usuário, senha, caminho e query ficam de fora, porque costumam carregar token). O teste `TestNoSecretIsLoggedInTheSource` (`pkg/logger/secrets_scan_test.go`) varre o código atrás de linhas de log que gravam um segredo e falha se uma voltar.

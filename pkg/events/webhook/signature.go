package webhook_producer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Assinatura do webhook.
//
// Antes o corpo de cada evento levava o token da instância (instanceToken), e
// quem recebia conferia o token. Agora o token não sai mais da EvoGo: o corpo
// vai sem ele, e cada tentativa de entrega (a primeira e cada repetição, também
// as da fila guardada no banco) leva dois cabeçalhos, calculados na hora do
// envio:
//
//	X-Evogo-Timestamp: os segundos Unix do envio, em decimal;
//	X-Evogo-Signature: "v1=" e o HMAC-SHA256, em hexadecimal minúsculo, de
//	                   "<timestamp>.<corpo enviado>", com o token da instância
//	                   (os bytes UTF-8 do mesmo valor que ia em instanceToken)
//	                   como chave.
//
// Quem recebe confere a assinatura com o token que já guarda e recusa um
// timestamp velho demais; por isso a assinatura é refeita a cada tentativa, com
// a hora dela, e nem ela nem o token são guardados com o evento.

const (
	HeaderTimestamp = "X-Evogo-Timestamp"
	HeaderSignature = "X-Evogo-Signature"
)

// TokenSource devolve o token atual da instância, a chave da assinatura. É
// consultado a cada tentativa, para um token trocado valer já na seguinte, e
// devolve ErrInstanceGone se a instância não existe mais.
type TokenSource func(ctx context.Context, instanceID string) (string, error)

// ErrInstanceGone diz que a instância foi apagada: o evento dela é descartado.
var ErrInstanceGone = errors.New("instance no longer exists")

var errNoTokenSource = errors.New("webhook signing key source not configured")

// tokensOrMissing troca uma fonte nil por uma que sempre falha: o evento fica
// esperando e o log avisa, em vez de sair sem assinatura ou derrubar a EvoGo.
func tokensOrMissing(tokens TokenSource) TokenSource {
	if tokens != nil {
		return tokens
	}
	return func(context.Context, string) (string, error) { return "", errNoTokenSource }
}

// signature calcula o valor de X-Evogo-Signature.
func signature(token string, timestamp int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write(strconv.AppendInt(nil, timestamp, 10))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// sign põe na requisição os cabeçalhos da assinatura, com a hora do envio.
func sign(req *http.Request, token string, at time.Time, body []byte) {
	timestamp := at.Unix()
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(timestamp, 10))
	req.Header.Set(HeaderSignature, signature(token, timestamp, body))
}

// withoutInstanceToken tira o campo instanceToken do primeiro nível do evento,
// onde todos os eventos o punham. O resto não muda: os valores são copiados
// byte a byte, e as chaves saem em ordem alfabética, como o json.Marshal do
// map que montou o evento já as deixava.
func withoutInstanceToken(payload []byte) []byte {
	if !bytes.Contains(payload, []byte(`"instanceToken"`)) {
		return payload
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return payload
	}
	if _, ok := fields["instanceToken"]; !ok {
		return payload
	}
	delete(fields, "instanceToken")
	out, err := json.Marshal(fields)
	if err != nil {
		return payload
	}
	return out
}

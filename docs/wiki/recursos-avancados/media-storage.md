# Armazenamento de Mídia

Sistema de armazenamento de arquivos de mídia do Evolution GO. Suporta MinIO, Amazon S3 e outros serviços compatíveis com S3.

## 📋 Índice

- [Visão Geral](#visão-geral)
- [Configuração](#configuração)
- [Estrutura de Arquivos](#estrutura-de-arquivos)
- [URLs Presignadas](#urls-presignadas)
- [Provedores Compatíveis](#provedores-compatíveis)
- [Exemplos Práticos](#exemplos-práticos)
- [Boas Práticas](#boas-práticas)

---

## Visão Geral

O Evolution GO armazena arquivos de mídia (imagens, vídeos, áudios, documentos) em **object storage** compatível com S3. Isso inclui serviços como MinIO, Amazon S3, Backblaze B2, DigitalOcean Spaces e outros.

### Por que Object Storage?

**Vantagens**:
- ✅ Escalável: suporta terabytes ou petabytes de dados
- ✅ Distribuído: alta disponibilidade e redundância
- ✅ Custo-efetivo: preços competitivos comparados a armazenamento tradicional
- ✅ Integração com CDN: acesso rápido globalmente
- ✅ Políticas de ciclo de vida: limpeza automática de arquivos antigos

**Comparado com armazenamento local (disco)**:
- ❌ Armazenamento local não escala horizontalmente
- ❌ Risco de perda de dados se o servidor falhar
- ❌ Complica deploys em clusters
- ❌ Sem redundância geográfica

### Arquitetura

```
┌─────────────┐
│  WhatsApp   │ Envia mídia
└──────┬──────┘
       │
       ▼
┌──────────────┐
│ Evolution GO │ Recebe arquivo
└──────┬───────┘
       │
       ▼
┌──────────────────────────────────────┐
│      MediaStorage Interface           │
└───────────────┬──────────────────────┘
                │
                ▼
┌─────────────────────────────────────┐
│       MinIO Storage Impl             │
│  (S3-Compatible Object Storage)      │
└───────────────┬─────────────────────┘
                │
                ▼
    ┌───────────────────────┐
    │   MinIO Server        │
    │   (ou S3, B2, etc)    │
    └───────────────────────┘
                │
                ▼
        ┌──────────────┐
        │  Bucket      │
        │  evolution-  │
        │  go-medias/  │
        └──────────────┘
```

---

## Configuração

### Variáveis de Ambiente

```env
# MinIO/S3 Endpoint
MINIO_ENDPOINT=s3.amazonaws.com

# Credenciais
MINIO_ACCESS_KEY=sua-access-key
MINIO_SECRET_KEY=sua-secret-key

# Bucket
MINIO_BUCKET=evolution-go-media

# Região (para AWS S3)
MINIO_REGION=us-east-1

# Usar SSL (true/false)
MINIO_USE_SSL=true
```

### Exemplo: MinIO Local (Docker)

```bash
# Rodar MinIO server
O exemplo completo de Compose exige a variável `MINIO_IMAGE`. Informe uma imagem MinIO de origem verificada, corrigida e identificada por digest. Não use uma tag flutuante. Forneça as credenciais por mecanismo seguro.

# Criar bucket via mc (MinIO Client)
docker run --rm   --network host   minio/mc alias set local http://localhost:9000 admin password

docker run --rm   --network host   minio/mc mb local/evolution-go-media

# .env
MINIO_ENDPOINT=localhost:9000
MINIO_ACCESS_KEY=admin
MINIO_SECRET_KEY=password
MINIO_BUCKET=evolution-go-media
MINIO_REGION=us-east-1
MINIO_USE_SSL=false
```

**Acesso Web Console**: http://localhost:9001

### Exemplo: AWS S3

```env
MINIO_ENDPOINT=s3.amazonaws.com
MINIO_ACCESS_KEY=AKIAIOSFODNN7EXAMPLE
MINIO_SECRET_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
MINIO_BUCKET=meu-bucket-evolution
MINIO_REGION=us-east-1
MINIO_USE_SSL=true
```

### Exemplo: Backblaze B2

```env
MINIO_ENDPOINT=s3.us-west-004.backblazeb2.com
MINIO_ACCESS_KEY=sua-key-id
MINIO_SECRET_KEY=sua-application-key
MINIO_BUCKET=meu-bucket
MINIO_REGION=us-west-004
MINIO_USE_SSL=true
```

### Exemplo: DigitalOcean Spaces

```env
MINIO_ENDPOINT=nyc3.digitaloceanspaces.com
MINIO_ACCESS_KEY=sua-spaces-key
MINIO_SECRET_KEY=sua-spaces-secret
MINIO_BUCKET=meu-space
MINIO_REGION=nyc3
MINIO_USE_SSL=true
```

---

## Estrutura de Arquivos

O caminho de cada objeto novo segue o formato `evolution-go-medias/<instância>/<sessão de conexão>/<objeto>.<extensão>`. A instância vem do cliente autenticado. A EvoGo cria os outros dois identificadores aleatoriamente. Mensagens de clientes diferentes podem repetir o mesmo ID sem compartilhar uma chave de objeto. Os métodos internos de consulta e exclusão exigem o escopo e o nome simples gerado pelo aplicativo. Caminhos completos e nomes antigos não são aceitos.

Nenhum objeto antigo é movido ou apagado. Uma nova sessão não obtém acesso automático ao prefixo anterior. Não há catálogo legado que comprove a titularidade dessas mídias. Qualquer recuperação de objetos anteriores requer conferência independente do dono. A empresa e o período de titularidade pertencem ao CRM. A sessão de conexão da EvoGo não equivale ao vínculo da empresa e não revoga um link já emitido.

## URLs Presignadas

A proteção depende de um bucket privado. A EvoGo não cria nem substitui políticas de bucket. Em instalações anteriores, verifique se ainda existe alguma permissão de leitura anônima. A mudança no aplicativo não revoga permissões persistidas nem links emitidos anteriormente.

O processo precisa de acesso apenas aos objetos do prefixo usado, sem permissão para administrar a política do bucket. Mantenha TLS ativo. A URL assinada dá acesso ao arquivo a quem a possuir. Não a registre em logs nem a compartilhe publicamente.

O adaptador gera um GET assinado por **15 minutos (900 segundos)** em `Store` e `GetURL`. A mensagem inclui o link criado no upload. O prazo começa na assinatura e inclui o tempo na fila de entrega. O destinatário deve tratar links vencidos como indisponíveis. Uma nova emissão requer autorização do consumidor e acesso ao objeto. O método interno `GetURL` não representa uma rota pública de renovação.

---

## Provedores Compatíveis

### Amazon S3

**Configuração**:
```env
MINIO_ENDPOINT=s3.amazonaws.com
MINIO_REGION=us-east-1
MINIO_USE_SSL=true
```

**Vantagens**:
- ✅ Mais confiável e testado
- ✅ Integração com CloudFront (CDN)
- ✅ Lifecycle policies avançadas
- ✅ Versionamento de objetos

**Desvantagens**:
- ❌ Mais caro que alternativas
- ❌ Vendor lock-in

### MinIO (Self-hosted)

**Configuração**:
```env
MINIO_ENDPOINT=minio.meu-dominio.com:9000
MINIO_REGION=us-east-1
MINIO_USE_SSL=true
```

**Vantagens**:
- ✅ Gratuito (self-hosted)
- ✅ Controle total
- ✅ Compatível com S3 API
- ✅ Bom para desenvolvimento

**Desvantagens**:
- ❌ Você gerencia infraestrutura
- ❌ Requer configuração de HA

### Backblaze B2

**Configuração**:
```env
MINIO_ENDPOINT=s3.us-west-004.backblazeb2.com
MINIO_REGION=us-west-004
MINIO_USE_SSL=true
```

**Vantagens**:
- ✅ Muito mais barato que S3 (1/4 do preço)
- ✅ Egress gratuito (até 3x storage)
- ✅ S3-compatible

**Desvantagens**:
- ❌ Não suporta bucket policies (usa presigned URLs)
- ❌ Menos integrações que AWS

### DigitalOcean Spaces

**Configuração**:
```env
MINIO_ENDPOINT=nyc3.digitaloceanspaces.com
MINIO_REGION=nyc3
MINIO_USE_SSL=true
```

**Vantagens**:
- ✅ Preço fixo ($5/mês por 250GB)
- ✅ CDN incluso
- ✅ Fácil configuração

**Desvantagens**:
- ❌ Limite de 250GB no plano básico
- ❌ Menos recursos que S3

### Wasabi

**Configuração**:
```env
MINIO_ENDPOINT=s3.wasabisys.com
MINIO_REGION=us-east-1
MINIO_USE_SSL=true
```

**Vantagens**:
- ✅ Sem custo de egress
- ✅ Preço competitivo
- ✅ S3-compatible

---

## Exemplos Práticos

### 1. Upload de Mídia

Quando o WhatsApp recebe uma imagem, vídeo ou documento:
1. O Evolution GO baixa o arquivo
2. Armazena automaticamente no object storage configurado
3. Gera uma URL presignada de acesso
4. A URL é incluída na resposta da API ou evento

### 2. Acesso a Mídia Armazenada

Para acessar um arquivo já armazenado:
- Use a URL presignada retornada durante o upload
- Após 15 minutos, o acesso exige nova autorização e assinatura.

### 3. Limpeza de Arquivos Antigos

Configure lifecycle policies no seu provedor para deletar automaticamente arquivos antigos:
- **AWS S3**: Configure regras de ciclo de vida no console
- **MinIO**: Use o comando `mc ilm` para configurar políticas
- **Outros**: Consulte a documentação do provedor

---

## Boas Práticas

### 1. Use Nomes de Arquivo Únicos

Gere nomes únicos para cada arquivo para evitar sobrescrever arquivos existentes:

**❌ Evite**: Usar nomes genéricos como `photo.jpg`, `video.mp4`

**✅ Recomendado**: Usar identificadores únicos como UUID ou timestamp:
- `photo-abc123-def456-ghi789.jpg`
- `video-20250111-103045.mp4`
- `document-550e8400-e29b-41d4.pdf`

### 2. Configure Content-Type Correto

O Evolution GO configura automaticamente o Content-Type baseado na extensão do arquivo:
- `.jpg`, `.jpeg` → `image/jpeg`
- `.png` → `image/png`
- `.mp4` → `video/mp4`
- `.pdf` → `application/pdf`
- `.ogg` → `audio/ogg`

### 3. Implemente Lifecycle Policies

**AWS S3**:
```json
{
  "Rules": [
    {
      "Id": "delete-old-media",
      "Status": "Enabled",
      "Prefix": "evolution-go-medias/",
      "Expiration": {
        "Days": 30
      }
    }
  ]
}
```

**MinIO**:
```bash
mc ilm add local/evolution-go-media   --prefix "evolution-go-medias/"   --expiry-days 30
```

### 4. Use CDN para Distribuição

**CloudFront (AWS)**:
1. Crie distribuição CloudFront
2. Aponte origin para bucket S3
3. URLs ficam: `https://d123456.cloudfront.net/evolution-go-medias/photo.jpg`

**DigitalOcean Spaces CDN** (automático):
```
https://bucket-name.nyc3.cdn.digitaloceanspaces.com/file.jpg
```

### 5. Monitore Uso e Custos

```bash
# AWS S3 - Tamanho total do bucket
aws s3 ls s3://bucket-name --recursive --summarize | grep "Total Size"

# MinIO
mc du local/evolution-go-media
```

### 6. Comprima Imagens Quando Possível

Para reduzir custos de armazenamento e transferência:
- Comprima imagens antes de armazenar
- Use formatos modernos como WebP quando possível
- Ajuste a qualidade JPEG para 80-90% (reduz tamanho sem perda significativa de qualidade)

### 7. Monitore Uso e Custos

Acompanhe regularmente:
- Tamanho total do bucket
- Número de arquivos armazenados
- Custos mensais de armazenamento e transferência
- URLs presignadas que expiraram

---

## Troubleshooting

### Erro: "failed to create MinIO client"

**Causa**: Credenciais ou endpoint incorretos.

**Solução**:
```bash
# Testar conexão com mc
mc alias set test https://endpoint access-key secret-key
mc ls test
```

### Erro: "bucket does not exist"

**Causa**: Bucket não foi criado.

**Solução**:
```bash
# Criar bucket
mc mb test/evolution-go-media

# Ou via AWS CLI
aws s3 mb s3://evolution-go-media
```

### URLs retornam 403 Forbidden

**Causa 1**: URL presignada expirou após 15 minutos.

**Solução**: Gere nova URL com `GetURL()`.

**Causa 2**: Bucket policy incorreta.

**Solução**: Confira se o principal que assina pode ler esse objeto e se a política não nega a operação. Mantenha a leitura anônima bloqueada.

### Upload muito lento

**Causa**: Latência de rede para região distante.

**Solução**:
1. Use região mais próxima do servidor
2. Use multipart upload para arquivos grandes (>5MB)
3. Configure timeout adequado

---

## Próximos Passos

- [Sistema de Eventos](./events-system.md) - Receber notificações de uploads
- [Conexão QR Code](./qrcode-connection.md) - Autenticação WhatsApp
- [Multi-Dispositivo](./multi-device.md) - Suporte Multi-Device
- [API de Mensagens](../guias-api/api-messages.md) - Enviar mídias via API

---

**Documentação gerada para Evolution GO v1.0**

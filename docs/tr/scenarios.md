# Senaryolar

Senaryo, birbirini izleyen isteklerin listesidir:

```yaml
# scenarios/order.yaml
name: place an order
steps:
  - request: POST /login
    save: { token: $.token }

  - request: POST /orders
    headers: { Authorization: "Bearer {{ token }}" }
    body: { items: [SKU-A, SKU-B] }
    save: { order: $.id }

  - request: GET /orders?after={{ order }}
```

`effectdiff trace` senaryoları çalışma ağacındaki kodla çalıştırır ve her isteğin ne yaptığını gösterir.
Yanıttan sonra süren işler de buna dahildir:

```console
$ effectdiff trace
place an order
  1. POST /login -> 200 (1.1ms)
  2. POST /orders -> 201 (12.5ms)
       begin  -> BEGIN
       INSERT INTO orders DEFAULT VALUES RETURNING id  -> INSERT 0 1
       INSERT INTO items (order_id, sku) SELECT $1, unnest($2::text[])  -> INSERT 0 2
       commit  -> COMMIT
       after the response: INSERT INTO audit (order_id) VALUES ($1)  -> INSERT 0 1
  3. GET /orders?after=4 -> 200 (3.2ms)
       SELECT o.id, array_agg(i.sku ORDER BY i.id) FROM orders o JOIN ...  -> SELECT 4
```

Bunları elle yazman şart değil:

- **`effectdiff record "sipariş ver"`** servisi taze test verisiyle başlatır ve bir adres yazar. Servisi
  o adresten tarayıcıyla ya da başka bir araçla kullan, sonra Ctrl-C bas. Token'lar ve oluşturduğun
  kayıtların kimlikleri yanıtlardan yeniden alınır; kaydın çalıştığından emin olmak için bir kez tekrar
  oynatılır. `--port 8080` ile frontend servisi her zamanki yerinde bulur.
- **`effectdiff import har file.har`** tarayıcının ağ sekmesinden dışa aktarılan dosyayı okur.
- **`effectdiff import openapi api.yaml`** örneği olan GET işlemlerini alır.
- **`effectdiff run -- npm test`** bunların yerine kendi entegrasyon testlerini iki sürüme karşı da
  çalıştırır. Testler servisi `$EFFECTDIFF_URL` adresinde bulur. İstekler tek tek geçer, böylece her
  sorgunun hangi isteğe ait olduğu bilinir.

Şifreler ve anahtarlar senaryoya hiçbir zaman yazılmaz. Kayıtta onların yerinde
`{{ env.EFFECTDIFF_PASSWORD }}` durur, değeri git'in yok saydığı `.effectdiff/secrets.yaml` dosyasındadır.
CI'da bu değişkeni sen tanımlarsın.

| Adımın anahtarı | Anlamı |
|---|---|
| `request` | Method ve path. Yönlendirmeler izlenmez |
| `headers` | İsteğin header'ları |
| `body` | JSON olarak gönderilir. Tek başına `"{{ id }}"` tipi korur, sayı sayı olarak kalır |
| `form`, `files` | Form alanları ve yüklenen dosyalar, path'ler senaryo dosyasına göredir |
| `graphql` | `query`, `variables` ve `operation` |
| `text` | Olduğu gibi gönderilir |
| `save` | Sonraki adımlar için değişkenler: `$.data[0].id`, `header Location` ya da `cookie csrf` |

Cookie'ler bir senaryo boyunca saklanır. Bütün senaryolar, config'deki sırayla, aynı veritabanını
kullanır:

```yaml
scenarios:
  - scenarios/*.yaml
```

İstekler tek tek gönderilir, bu yüzden bir sorgu hangi istek sürerken başladıysa ona aittir. Çalışan
sorgu ve açık transaction kalmayıp 50 ms boyunca bir şey olmayınca, en geç 2 saniye sonra, adım biter.
`settle: { quiet: 100ms, limit: 5s }` bunu değiştirir. Daha da geç başlayan arka plan işleri, en az bir
koşuda zamanında başladıysa yine tanınır.

İki dosyanın JSON Schema'sı [schema](../../schema) klasöründe, tam projeler [examples](../../examples)
klasöründe. Bunların denediği diller, sürücüler ve HTTP istemcileri [Uyumluluk](compatibility.md)
sayfasında.

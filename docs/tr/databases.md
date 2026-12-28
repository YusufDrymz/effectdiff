# Veritabanları ve diğer servisler

## PostgreSQL

```yaml
service:
  # ...
  env:
    DATABASE_URL: "{{ postgres.main.url }}"

dependencies:
  postgres.main:
    version: 17
    setup:
      - migrate up          # a command, run in the checkout of each version
      - sql: seed.sql       # or a file
```

Her sürüm Docker'da kendi sunucusunu alır ve onu kendi migration'larıyla hazırlar. Servis veritabanıyla
bir proxy üzerinden konuşur, `--queries` geçen sorguları yazar:

```console
$ effectdiff up --queries
base  http://localhost:52811  (3f2c9a1b7e)
head  http://localhost:52812  (a94be07c55 + uncommitted changes)
base     1.34ms  SELECT o.id, array_agg(i.sku ORDER BY i.id) FROM orders o JOIN ... -> SELECT 3
head      900µs  SELECT id, NULL::text[] FROM orders ORDER BY id -> SELECT 3
head      640µs  SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1 -> SELECT 1
head      310µs  SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1 -> SELECT 1
head      290µs  SELECT array_agg(sku ORDER BY id) FROM items WHERE order_id = $1 -> SELECT 1
```

Proxy şifreleme yapmaz, bu yüzden TLS'te ısrar eden bir istemci (`sslmode=require`) bağlanamaz. Verilen
URL'de `sslmode=disable` bulunur.

## MySQL ve MariaDB

`mysql.<ad>` ya da `mariadb.<ad>` adlı bir bağımlılık aynı biçimde çalışır ve `version`, `image`, `setup`
anahtarlarını alır. `url`, `host`, `port`, `user`, `password` ve `database` değerlerini, bir de Go
sürücüsünün biçiminde `dsn` sunar. Setup komutları `MYSQL_HOST`, `MYSQL_TCP_PORT` ve `MYSQL_PWD` alır.

Burada yazmalar sorgulara göre karşılaştırılır, bu yüzden trigger ya da cascade'in yaptığı görünmez.

## Redis ve Valkey

`redis.<ad>` ve `valkey.<ad>`; `version` ya da `image` ve komutlardan oluşan `setup` adımları alır. `url`,
`host` ve `port` sunar. Anahtarlar kalıbına göre karşılaştırılır, `cart:42` için kalıp `cart:{id}` olur.
Eksik bir invalidation, cache'te başka bir değer ya da her eleman için ayrı bir `GET` farktır.

## Docker Compose

Projende compose dosyası varsa effectdiff veritabanlarının `version` değeri yerine onu kullanabilir.
Servisin her sürümü bütün ortamın kendine ait bir kopyasını alır:

```yaml
compose:
  file: compose.yaml        # or a list
  without: [api]            # the service under test, and what else must not start

service:
  # ...
  env:
    DATABASE_URL: "{{ postgres.main.url }}"
    SEARCH_URL: "http://{{ compose.search.9200 }}"

dependencies:
  postgres.main:
    compose: db             # a service of the compose file
    setup: [migrate up]     # optional, runs once the services are healthy
```

Veritabanı compose dosyasındakidir; imajı, ayarları ve init script'leri aynıdır, proxy de her zamanki gibi
önünde durur. Kullanıcı, şifre ve veritabanı adı servisin `environment` bölümünden (`POSTGRES_*`,
`MYSQL_*`, `MARIADB_*`, `REDIS_PASSWORD` ya da `--requirepass`) gelir, eksikler resmi imajların
varsayılanlarıyla tamamlanır. `*_PASSWORD_FILE` desteklenmez. `{{ compose.<servis>.<port> }}` kopyadaki
başka bir servisin adresidir.

Kopya, compose dosyalarını o sürümün kodundan alır; değişen bir init script'i de böylece karşılaştırmaya
girer. `.env` gibi git'in yok saydığı dosyalar orada bulunmaz, shell'indeki değişkenler bulunur. Çalışan
projene dokunulmaz: adlar ve portlar farklıdır, volume'lar boş başlar. Değişen satırları okumak için
PostgreSQL `wal_level=logical` ister; effectdiff bunu kopyada ayarlar ve onu bir kez yeniden başlatır. Bu
mümkün değilse söyler ve sorguları karşılaştırır. Küçük bir örnek:
[examples/go-postgres/effectdiff.compose.yaml](../../examples/go-postgres/effectdiff.compose.yaml).

## Diğer servisler

Servisinin HTTP ile çağırdığı servisleri yaz, effectdiff onlara gönderilenleri karşılaştırsın:

```yaml
service:
  env:
    PAYMENTS_URL: "{{ http.payments.url }}"

dependencies:
  http.payments:
    upstream: https://api.payments.example
  http.mail:
    stubs:
      - request: POST /messages
        status: 202
        body: { queued: true }
```

`effectdiff trace --record` senaryoları bir kez gönderir, gerçek servisleri çağırır ve yanıtlarını
`.effectdiff/recordings/` altında saklar. O klasörü commit et. Bundan sonra iki sürüm de kayıtlı yanıtları
alır ve makinenden dışarı bir şey çıkmaz. Gizli görünen header, parametre ve alanlar yazılmadan önce
değiştirilir, yine de commit etmeden önce kayda göz at.

| `mode` | Yanıtı kim verir |
|---|---|
| `recorded` | Kayıt. Varsayılan budur. Kayıtta olmayan bir çağrı 502 alır ve raporlanır |
| `stub` | Config'deki yanıtlar |
| `live` | Gerçek servis, her koşuda birkaç kez ve bütün sonuçlarıyla. Yalnızca sandbox ortamları için |

Böyle tek bir bağımlılık bile varsa servis proxy değişkenlerini (`HTTPS_PROXY` ve benzerleri) ve bu koşu
için üretilmiş bir sertifikayı da alır; sabit adreslere giden çağrılar da böylece görülür. Ne kadar iyi
çalıştığı dile bağlıdır. macOS'ta Go sertifikayı kabul etmez, Node.js değişkenleri 22.21 sürümünden
itibaren okur. `{{ http.<ad>.url }}` içindeki adres her zaman çalışır.

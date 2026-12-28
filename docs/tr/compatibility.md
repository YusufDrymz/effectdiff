# Uyumluluk

[examples](../../examples) klasöründeki servislerle denenenler. Her biri bir container'da çalışır ve üç
kez kendisiyle karşılaştırılır; bunda hiçbir fark çıkmamalıdır. Sonra kaybolan bir yazma, yanlış kaydı
gösteren bir satır ve iki kez yapılan bir ödemeyle denenir. Hepsi bulunur. Bunu
`.github/workflows/compat.yml` tekrarlar.

## Denenenler

| Örnek | Runtime | Veritabanı erişimi | Cache | HTTP istemcileri |
|---|---|---|---|---|
| node-express | Node.js 24.24.0, Express 5.3.0 | pg 8.23.1, parametreli sorgular | redis 6.4.0 | `fetch` |
| node-prisma | Node.js 24.24.0, Express 5.3.0 | Prisma 7.10.1, `@prisma/adapter-pg` ile | | `node:http`, `node:https` |
| python-fastapi | Python 3.13.18, FastAPI 0.170.1 | SQLAlchemy 2.1.10, psycopg 3.3.11 | redis 8.2.1 | requests 2.34.2, httpx 0.29.0 (HTTPS) |
| java-spring | Java 21, Spring Boot 4.2.1 | pgjdbc 42.7.15, HikariCP 7.1.0, `JdbcTemplate` | Lettuce 7.8.0 | `RestTemplate`, `java.net.http` (HTTPS) |
| php-pdo | PHP 8.4.29, yerleşik sunucu | PDO mysqlnd, sunucuda prepare | phpredis 6.4.0 | curl eklentisi, libcurl 8.24.0 |

Sunucular: PostgreSQL 17.12, MySQL 8.4.13, Redis 8.6.10.

İki HTTP istemcisi yazan yerde HTTPS çağrısını ikincisi yapar. O çağrı sabit bir adrese gider, yani
effectdiff'e yalnızca proxy değişkenleri ve sertifikasıyla ulaşır.

Sürücüler varsayılan ayarlarıyla çalışır, yalnızca PDO'da prepared statement emülasyonu kapalıdır.
Veritabanına TLS gibi başka ayarlar denenmedi.

## Kendiliğinden çalışmayanlar

### PHP sertifikayı kendiliğinden kabul etmez

`CURL_CA_BUNDLE` tanımlı olsa bile `php:8.4.29-cli-alpine3.25` imajındaki curl eklentisinin HTTPS çağrısı
`SSL certificate problem: unable to get local issuer certificate` hatasını verir. Bu değişken curl
komutuna aittir, bu yüzden kodun onu aktarması gerekir:

```php
if ($bundle = getenv('CURL_CA_BUNDLE')) {
    curl_setopt($curl, CURLOPT_CAINFO, $bundle);
}
```

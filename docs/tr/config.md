# Config dosyası

| Anahtar | Anlamı |
|---|---|
| `build` | Servisi derleyen komut, isteğe bağlı |
| `start` | Servisi başlatan komut. Port `$PORT` ve `{{ service.port }}` içinde gelir |
| `dockerfile` | `build` ve `start` yerine bir container derleyip çalıştırır, `port` ister |
| `port` | Container'ın dinlediği port |
| `ready` | Servis hazır olunca 400'ün altında yanıt veren path. Verilmezse her HTTP yanıtı yeterli sayılır |
| `ready_timeout` | Bunun için ne kadar bekleneceği, varsayılan `1m` |
| `env` | Servisin ortam değişkenleri |

Bir bağımlılığın adı `postgres.<ad>` biçimindedir ve şu anahtarları alır:

| Anahtar | Anlamı |
|---|---|
| `version` | PostgreSQL sürümü, resmi imajın bir tag'i |
| `image` | Onun yerine başka bir imaj, örneğin extension içeren bir tane |
| `setup` | Şemayı ve test verisini oluşturan adımlar, sırayla. `sql: migrations/*.sql` bütün dosyaları ada göre çalıştırır |

Karşılığında `{{ postgres.<ad>.url }}` ve aynı biçimde `host`, `port`, `user`, `password` ve `database`
değerlerini sunar. Setup komutları ayrıca `PGHOST` ve `psql` komutunun okuduğu diğer değişkenleri alır.

MySQL, Redis, compose dosyasındaki servisler ve başka servislere giden çağrılar
[Veritabanları ve diğer servisler](databases.md) sayfasında.

Git'in yok saydığı dosyalar geçici kopyalarda bulunmaz. Servisin `node_modules` gibi birine ihtiyacı
varsa onu `build` içinde oluştur.

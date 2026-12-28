# effectdiff

[English](README.md)

Git kodda neyin değiştiğini gösterir. effectdiff davranışta neyin değiştiğini gösterir.

Bir servisin eski ve yeni sürümünü yan yana çalıştırır, ikisine de aynı istekleri gönderir.
Yanıtları, çalışan SQL sorgularını, yazılan satırları ve dışarıya yapılan çağrıları karşılaştırır.

![effectdiff yanlış siparişi gösteren bir audit satırını ve her satır için ayrı çalışan bir sorguyu buluyor](docs/demo/demo.gif)

Bu örnekte iki sürümün yanıtları aynı. Ama audit kaydı artık başka bir siparişi gösteriyor, liste de
her sipariş için ayrı bir sorgu atıyor.

- Koduna dokunmaz. Servis ile veritabanının arasında proxy olarak durur.
- Kararı dil modeli değil kurallar verir. Aynı değişiklik aynı sonucu verir.
- Aynı işi yapan farklı bir sorguyu sorun diye göstermez.
- Her şey senin makinende ya da CI ortamında çalışır. Hesap yok, kullanım verisi toplanmaz.

## Kurulum

```sh
brew install yusufdrymz/tap/effectdiff
```

ya da

```sh
go install github.com/YusufDrymz/effectdiff/cmd/effectdiff@latest
```

Linux, macOS ve Windows için hazır dosyalar
[releases](https://github.com/YusufDrymz/effectdiff/releases) sayfasında, Linux makineler için bir de
[imaj](docs/tr/ci.md#imaj) var. git ve Docker gerekir. Windows'ta yalnızca Docker istemeyen
bölümler test ediliyor.

## Başlangıç

Projenin içinde:

```console
$ effectdiff init
```

`init` Go, Node.js ve Python projelerini tanır; migration, health check ve route'ları bulur, servis
çalışana kadar tahminlerini dener. Diğer dillerde [örneklerden](examples) birini temel al.
Sonra bir şey değiştir ve karşılaştır:

```console
$ effectdiff run
```

`effectdiff show F1` bir farkı açıklar. `.effectdiff/report.html` her istekte iki sürümün ne yaptığını
gösterir:

![Rapor: her sürüm için bir şerit var, davranış ayrılınca şeritler de ayrılıyor](docs/demo/report.png)

Fark bilerek yapıldıysa `effectdiff accept F1 --reason "yeni metin"` bunu commit edeceğin bir dosyaya
yazar. Bir şey çalışmazsa `effectdiff doctor` ne yapman gerektiğini söyler.

İki sürüm de geçici git worktree'lerine çıkarılır; dosyaların, index ve branch olduğu gibi kalır.
Ctrl-C her şeyi durdurur ve geçici kopyaları siler.

## İstekler

Senaryo, birbirini izleyen isteklerin listesidir:

```yaml
name: sipariş ver
steps:
  - request: POST /login
    save: { token: $.token }

  - request: POST /orders
    headers: { Authorization: "Bearer {{ token }}" }
    body: { items: [SKU-A, SKU-B] }
```

Elle yazman şart değil. `effectdiff record` sen servisi kullanırken kaydeder, `effectdiff import` HAR
ve OpenAPI dosyalarını okur, `effectdiff run -- npm test` de elindeki entegrasyon testlerini kullanır.

## Neleri anlar

| | |
|---|---|
| İstekler | HTTP üzerinden JSON, GraphQL, form ve dosya yükleme |
| Veritabanları | PostgreSQL, MySQL, MariaDB, Redis, Valkey; Docker imajından ya da compose dosyandan |
| Dış çağrılar | HTTP ve HTTPS; yanıt kayıttan, config'den ya da gerçek servisten gelir |
| CI | Pull request yorumuyla GitHub Actions, GitLab, JUnit, JSON |
| Diller | İngilizce, Türkçe, İspanyolca, Almanca, Brezilya Portekizcesi, Basitleştirilmiş Çince, Japonca |

`make bench` [küçük bir mağazaya](bench/shop) bilinen 42 bozulmayı ve 20 zararsız refactor'ı uygular.
Biri kaçarsa ya da boşuna alarm verirse CI kırılır.

gRPC, WebSocket ve mesaj kuyruklarını anlamaz. MySQL'de trigger'ların yaptığını göremez.

## Belgeler

Web sitesi: [effectdiff.yusufdariyemez.com/tr](https://effectdiff.yusufdariyemez.com/tr/).

- [Karşılaştırma nasıl çalışır](docs/tr/comparing.md), önem dereceleri, canlı sayfa ve `--watch`
- [Senaryolar](docs/tr/scenarios.md)
- [Veritabanları ve diğer servisler](docs/tr/databases.md)
- [Config](docs/tr/config.md)
- [CI](docs/tr/ci.md)
- Diller, sürücüler ve HTTP istemcileriyle [uyumluluk](docs/tr/compatibility.md)

Komut satırının dili sırayla `--lang`, `EFFECTDIFF_LANG` ve sistem diline göre seçilir, CI'da
İngilizce kalır. Rapor tarayıcının dilini izler, menüden değiştirilebilir.

## Derleme

```sh
make build
./bin/effectdiff version
```

Rapor sayfası Vue ile yazıldı ve derlenmiş haliyle repoda duruyor, bu yüzden yalnızca Go yeter.
`web` altında bir şey değişince `make web` çalıştır; Node.js 22 ya da üstü ister.

Web sitesi, `site` içinde `npm ci && npm run build` ile `docs` klasöründen üretilir. Testleri, `docs/tr`
altındaki Türkçe sayfaların İngilizceleriyle aynı bölümleri ve kodu içermesini ister.

## Lisans

[MIT](LICENSE)

# Karşılaştırma nasıl çalışır

`effectdiff run` iki sürüme de aynı [senaryoları](scenarios.md) gönderir. Base, branch'inin ana daldan
ayrıldığı commit'tir; `--base` ile başkasını seçebilirsin.

Çıkış kodu önemli bir şey değişmediyse 0, değiştiyse 1, karşılaştırmanın kendisi başarısız olduysa 2
olur. Base sürümünde bile yarıda kalan bir senaryo da 2 verir. `--json` sonucu başka programlar için yazar.

- `.effectdiff/report.html` her istekte iki sürümün ne yaptığını yan yana gösterir. İnternetsiz çalışan
  tek bir dosyadır, CI onu artifact olarak saklayabilir. Kısayollar için `?` tuşuna bas. Farklı çıkan
  değerler içinde yer alır, o yüzden dosyaya log gibi davran.
- `effectdiff show F1` bir farkı, iki sürümün çalıştırdığı sorgularla açıklar.
- `effectdiff accept F1 --reason "yeni metin"` farkı bilerek yapılmış diye işaretler. Kayıt
  `.effectdiff/accepted.yaml` dosyasına yazılır; onu commit eder, değişiklikle birlikte incelersin.
  Davranış yeniden değişirse fark geri gelir.

| Önem | Örnekler |
|---|---|
| kırıcı | Başka bir status code, kaybolan, null olan ya da tipi değişen bir alan, kaybolan bir yazma, başka bir kaydı gösteren bir referans |
| dikkat | Başka bir değer, yeni bir yazma, her satır için ayrı sorgu (N+1), hata veren bir sorgu, başka bir servise giden eksik, tekrarlanan ya da farklı bir çağrı |
| zararsız | Yeni bir alan, aynı işi yapan başka bir SQL, başka bir sıra. Çıkış kodunu etkilemez |

Boşuna alarm vermemek için tahmin yürütmez, şunları yapar:

- Base iki kez, her seferinde taze test verisiyle çalışır. Bu iki koşu arasında farklı çıkan şey
  rastgeledir, onun yalnızca tipi ve varlığı karşılaştırılır.
- Yazmalar sorgunun metnine göre değil, veritabanında değişen satırlara göre karşılaştırılır. Trigger ya
  da cascade ile yazılan satırlar sayılır, aynı işi yapan başka bir sorgu sayılmaz.
- Veritabanının ya da servisin ürettiği kimlikler iki sürüm arasında eşlenir. Sipariş 4'ün sipariş 5
  olması sorun değildir, yeter ki 4'ü gösteren her şey artık 5'i göstersin.
- Zamanlar, isteğe ya da test verisinin oluşturulduğu ana göre karşılaştırılır.
- Geri alınan bir transaction'ın yazdıkları sayılmaz.
- Fark varsa iki sürüm de bir kez daha çalışır. Yeniden görünmeyen fark kararsız olarak listelenir.
  Rastgele seçim gibi şansa bağlı senaryolar dört koşu daha alır.

Bunun ne kadar iyi çalıştığı ölçülüyor: `make bench` [küçük bir mağazaya](../../bench/shop) bilinen 42
bozulmayı ve 20 zararsız refactor'ı uygular. Biri kaçarsa ya da boşuna alarm verirse CI kırılır.

Kapsam dışında kalanlar: MySQL ve MariaDB'de trigger ve cascade'lerin yaptıkları, yanıta yansımayan
sorgu sonuçları, gRPC ve WebSocket.

## Tarayıcıda ve çalışırken

```console
$ effectdiff run --watch
$ effectdiff ui
```

`run --watch`, git'in yok saymadığı bir dosya her değiştiğinde yeniden karşılaştırır ve Ctrl-C'ye kadar
sürer. Base'in commit'i, config, senaryolar ve kayıtlar aynı kaldıkça base yeniden çalışmaz; yalnızca
yeni sürüm derlenip başlatılır. On dakika geçince, gün değişince, test komutu ya da `mode: live`
bağımlılığı varsa base yeniden çalışır.

`effectdiff ui` son sonucu `127.0.0.1` üzerinde gösterir ve tarayıcıyı açar. Raporla aynı sayfadır; oradan
karşılaştırma başlatabilir, ne yaptığını izleyebilir ve bir farkı gerekçesiyle kabul edebilirsin. Kabul,
`effectdiff accept` gibi `accepted.yaml` dosyasına yazılır. `--watch` eklersen sayfa değişikliklerini
izler. Yazılan adreste rastgele bir token vardır; komut çalıştığı sürece adresi bilen sayfayı kullanabilir.

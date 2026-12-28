# CI'da effectdiff

`effectdiff run` sonucunu `.effectdiff/` altına yazar. `effectdiff report` son sonucu CI'ın
gösterebileceği bir biçime çevirir:

```sh
effectdiff report --format markdown --output comment.md   # for a pull request comment
effectdiff report --format junit --output effectdiff.xml  # one test case per request
effectdiff report --format json                           # the whole result
```

Markdown'ın sonunda, yorumun yeniden bulunmasını sağlayan gizli bir işaret vardır. Bir repodaki her
servise ayrı bir `--key` ver. Servisten gelen değerler düz metin olarak gösterilir: kimseyi
etiketleyemez, issue bağlayamaz, görsel yükleyemez, HTML ekleyemez. Yorum 60.000 karakterin altında kalır.

JUnit'te kırıcı ya da dikkat düzeyinde farkı olan istek başarısız sayılır.

## GitHub Actions

```yaml
# .github/workflows/effectdiff.yml
name: effectdiff
on: pull_request

permissions:
  contents: read
  pull-requests: write

jobs:
  effectdiff:
    runs-on: ubuntu-latest   # Linux with Docker
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0              # effectdiff looks for where the branch started
          persist-credentials: false  # the code under test needs no token
      # Set up here what your service needs to build and start.
      - uses: YusufDrymz/effectdiff/action@main
```

Action karşılaştırmayı çalıştırır, job özetini yazar, `report.html` dosyasını `effectdiff-report`
artifact'ı olarak yükler ve pull request'te tek bir yorumu güncel tutar. Job effectdiff'in çıkış koduyla
biter: 0 önemli fark yok, 1 fark var, 2 karşılaştırma başarısız. Engellemeden bildirmek için adıma
`continue-on-error: true` ekle.

| Girdi | Varsayılan | Anlamı |
|---|---|---|
| `version` | `source` | `source` action'ın kendi kodunu Go ile derler. `v1.2.3` ya da `latest` bir release indirir |
| `config` | `effectdiff.yaml` | Config dosyası, `working-directory` klasörüne göre |
| `args` | | `effectdiff run` için ek argümanlar, örneğin `-- npm test`. Boşluk ve satır sonlarından bölünür, tırnak desteklenmez |
| `working-directory` | `.` | Çalışılacak klasör |
| `comment` | `true` | Pull request'e yorum yaz |
| `key` | | Action birden çok kez çalışıyorsa servisin adı |
| `token` | `github.token` | Yorum için token |

Base, pull request'in hedef dalıyla ortak olan son commit'tir. `args` içindeki `--base` başkasını seçer.

### Token'la birlikte ne çalışır

effectdiff iki sürümün servisini derleyip başlatır ve test komutunu çalıştırır. Yani pull request'in kodu,
yorumu yazan adımla aynı job'da ve aynı runner'da çalışır. Yukarıdaki workflow'da o job'un
`pull-requests: write` yetkili bir token'ı vardır. Orada çalışan kod, bir bağımlılığın kurulum script'i
dahil, sonraki bir adımın çalıştıracağı dosyaları değiştirip bu token'ı ele geçirebilir. Fork'lardan ve
Dependabot'tan gelen pull request'ler salt okunur token alır, bunu yapamaz.

Reponda bunu istemiyorsan kodu çalıştıran job'u salt okunur bırak ve yorumu ikinci bir workflow yazsın:

```yaml
# .github/workflows/effectdiff.yml
name: effectdiff
on: pull_request

permissions:
  contents: read

jobs:
  effectdiff:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
          persist-credentials: false
      - uses: YusufDrymz/effectdiff/action@main
        with:
          comment: false
```

```yaml
# .github/workflows/effectdiff-comment.yml
name: effectdiff comment
on:
  workflow_run:
    workflows: [effectdiff]
    types: [completed]

permissions:
  actions: read
  pull-requests: write

jobs:
  comment:
    if: github.event.workflow_run.event == 'pull_request'
    runs-on: ubuntu-latest
    steps:
      - uses: YusufDrymz/effectdiff/action/comment@main
```

Bu, fork'ları da kapsar, yani sonraki bölümdeki workflow'un yerine geçer. Token'ı çalışan koddan korur,
branch push edebilen birinden korumaz: kendi repondan gelen bir pull request workflow dosyasını değiştirip
daha çok yetki isteyebilir. Yorumun içeriği de o kodun koşusundan gelir, aşağıya bak.

### Fork'lardan gelen pull request'ler

Token'ları salt okunurdur; action bunu bir bildirimle söyler ve yorum yazmaz. Dependabot'a da aynı
davranılır. Yorumu, ana dalının koduyla çalışan ikinci bir workflow yazabilir:

```yaml
# .github/workflows/effectdiff-comment.yml
name: effectdiff comment
on:
  workflow_run:
    workflows: [effectdiff]   # the name of the workflow above
    types: [completed]

permissions:
  actions: read
  pull-requests: write

jobs:
  comment:
    if: >-
      github.event.workflow_run.event == 'pull_request' &&
      (github.event.workflow_run.head_repository.full_name != github.repository ||
       github.event.workflow_run.actor.login == 'dependabot[bot]')
    runs-on: ubuntu-latest
    steps:
      - uses: YusufDrymz/effectdiff/action/comment@main
```

Bu workflow yazma yetkisiyle çalışır ve güvenilmeyen kodun geride bıraktığını okur. Bu yüzden:

- Repoyu checkout etmez, artifact'tan hiçbir şey çalıştırmaz.
- Pull request numarasını ancak o koşunun branch'inde, denenen commit'te açık olan tek pull request buysa
  kabul eder. Aynı commit iki dala karşı açıksa ya da pull request o ana kadar kapandıysa kimseye yazmaz.
- Artifact'tan boyut sınırıyla iki dosya okur ve yorumu sonuçtan yeniden yazar, böylece metnin zararsız
  hale getirilmesi fork'a bağlı kalmaz.

Fork yine de kendi koşusunun ne bildirdiğini değiştirebilir. Fork'taki yorumu yazarının beyanı olarak oku,
tek denetim olarak kullanma. Bu workflow'a pull request'in checkout'unu ekleme, yerine
`pull_request_target` da kullanma: ikisi de yabancı birinin koduna yazma yetkili token verir.

`workflow_run` ile çalışan workflow'lar ancak ana dalda bulunduklarında başlar.

### Release dosyaları

`version: v1.2.3` ile action release'in şu dosyalarını indirir:

- içinde `effectdiff` bulunan `effectdiff_1.2.3_<linux|darwin>_<amd64|arm64>.tar.gz`
- her biri için bir `sha256sum` satırı içeren `checksums.txt`

Checksum bozuk bir indirmeyi yakalar. Birinin değiştirdiği bir release'e karşı korumaz. Bu senin için
önemliyse action'ı bir commit'e sabitle.

## İmaj

`ghcr.io/yusufdrymz/effectdiff` imajında effectdiff, git ve docker komutu vardır; üzerinde yalnızca Docker
kurulu Linux makineler içindir. İmajda derleyici olmadığı için servis kendi `dockerfile` dosyasıyla
derlenmelidir:

```sh
docker run --rm --network host \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /tmp:/tmp -v "$PWD:$PWD" -w "$PWD" \
  ghcr.io/yusufdrymz/effectdiff run
```

`$PWD` reponun kökü olmalıdır. Path'ler içeride ve dışarıda aynı olmalıdır, çünkü makinenin Docker'ı
dosyaları oradan bağlar. Socket'e erişen o Docker'ı yönetebilir, `.effectdiff` içindeki dosyalar da root'a
ait olur. Docker Desktop kullanıyorsan bunun yerine programın kendisini kur.

## GitLab

effectdiff container'larına `127.0.0.1` üzerinden ulaşır, bu yüzden job Docker'ın çalıştığı yerde
çalışmalıdır: shell executor kullanan bir runner'da ya da Docker socket'ine sahip olan ve host ağını
kullanan bir Docker executor'da. `docker:dind` servisiyle çalışmaz. Job git, Go, Docker, curl ve jq ister.

Merge request notu için `api` yetkili bir project access token oluştur ve `EFFECTDIFF_TOKEN` adıyla,
maskelenmiş bir değişken olarak sakla. `CI_JOB_TOKEN` not yazamaz. Bir branch'te `.gitlab-ci.yml` dosyasını
değiştirebilen herkes o pipeline'ın değişkenlerini okuyabilir, bu yüzden token'ın rolünü düşük tut.

```yaml
effectdiff:
  tags: [docker-shell]   # your runner
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  variables:
    GIT_DEPTH: 0
  script:
    - go install github.com/YusufDrymz/effectdiff/cmd/effectdiff@main
    - export PATH="$(go env GOPATH)/bin:$PATH"
    - target=$CI_MERGE_REQUEST_TARGET_BRANCH_NAME
    - git fetch origin "+refs/heads/$target:refs/remotes/origin/$target"
    - |
      code=0
      # The code under test does not get the token.
      env -u EFFECTDIFF_TOKEN effectdiff run --base "origin/$target" || code=$?
      [ "$code" -le 1 ] || exit "$code"
      effectdiff report --format junit --output effectdiff.xml
      effectdiff report --format markdown --output effectdiff.md

      if [ -n "$EFFECTDIFF_TOKEN" ]; then
        api="$CI_API_V4_URL/projects/$CI_PROJECT_ID/merge_requests/$CI_MERGE_REQUEST_IID/notes"
        auth="PRIVATE-TOKEN: $EFFECTDIFF_TOKEN"
        me=$(curl -fsS -H "$auth" "$CI_API_V4_URL/user" | jq .id)
        note=$(curl -fsS -H "$auth" "$api?per_page=100" | jq --argjson me "$me" 'first(.[]
          | select(.author.id == $me and (.body | sub("\\s+$"; "") | endswith("<!-- effectdiff-report -->")))
          | .id)')
        if [ -n "$note" ]; then
          curl -fsS -o /dev/null -H "$auth" -X PUT --data-urlencode "body@effectdiff.md" "$api/$note"
        else
          curl -fsS -o /dev/null -H "$auth" -X POST --data-urlencode "body@effectdiff.md" "$api"
        fi
      fi
      exit "$code"
  allow_failure:
    exit_codes: 1   # differences are a warning, remove this to block
  artifacts:
    when: always
    paths:
      - .effectdiff/report.html
    reports:
      junit: effectdiff.xml
```

`--key` verilirse işaret `<!-- effectdiff-report:<key> -->` olur.

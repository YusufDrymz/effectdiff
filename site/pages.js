// The pages made from docs/, in the order of the menu. Titles come from the
// files themselves, the descriptions are for search engines.
export const pages = [
  {
    slug: 'comparing',
    nav: { en: 'Comparison', tr: 'Karşılaştırma' },
    description: {
      en: 'How effectdiff compares two versions of a service: severities, exit codes, how false alarms are avoided, the report and watch mode.',
      tr: 'effectdiff bir servisin iki sürümünü nasıl karşılaştırır: önem dereceleri, çıkış kodları, boşuna alarmın önlenmesi, rapor ve watch modu.',
    },
  },
  {
    slug: 'scenarios',
    nav: { en: 'Scenarios', tr: 'Senaryolar' },
    description: {
      en: 'Scenarios are the requests effectdiff sends to both versions. Write them in YAML, record them, import HAR or OpenAPI, or use your own tests.',
      tr: 'Senaryolar, effectdiff\'in iki sürüme de gönderdiği isteklerdir. YAML ile yaz, kaydet, HAR ya da OpenAPI\'den al veya kendi testlerini kullan.',
    },
  },
  {
    slug: 'databases',
    nav: { en: 'Databases', tr: 'Veritabanları' },
    description: {
      en: 'Set up PostgreSQL, MySQL, MariaDB, Redis, Valkey, Docker Compose and calls to other HTTP services for a comparison with effectdiff.',
      tr: 'effectdiff ile karşılaştırma için PostgreSQL, MySQL, MariaDB, Redis, Valkey, Docker Compose ve diğer HTTP servislerinin ayarları.',
    },
  },
  {
    slug: 'config',
    nav: { en: 'Config', tr: 'Config' },
    description: {
      en: 'The keys of effectdiff.yaml: how a service is built and started, when it is ready, and which databases it needs.',
      tr: 'effectdiff.yaml anahtarları: servis nasıl derlenir ve başlatılır, ne zaman hazırdır, hangi veritabanlarını ister.',
    },
  },
  {
    slug: 'ci',
    nav: { en: 'CI', tr: 'CI' },
    description: {
      en: 'Run effectdiff on every pull request with GitHub Actions or GitLab, with a comment, a JUnit report and safe handling of forks.',
      tr: 'effectdiff\'i her pull request\'te GitHub Actions ya da GitLab ile çalıştır: yorum, JUnit raporu ve fork\'lar için güvenli kurulum.',
    },
  },
  {
    slug: 'compatibility',
    nav: { en: 'Compatibility', tr: 'Uyumluluk' },
    description: {
      en: 'Languages, frameworks, database drivers and HTTP clients that effectdiff is tested with, and what does not work by itself.',
      tr: 'effectdiff\'in denendiği diller, framework\'ler, veritabanı sürücüleri ve HTTP istemcileri ile kendiliğinden çalışmayanlar.',
    },
  },
]

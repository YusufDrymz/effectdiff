# Terms of the report

The words the HTML report uses, so that the seven languages stay consistent. The texts are in `web/src/messages/`.

| en | tr | es | de | pt-BR | zh-CN | ja |
|---|---|---|---|---|---|---|
| difference (finding) | fark | diferencia | Unterschied | diferença | 差异 | 差分 |
| request | istek | petición | Request | requisição | 请求 | リクエスト |
| response | yanıt | respuesta | Response, Antwort | resposta | 响应 | レスポンス、応答 |
| statement (SQL) | sorgu | consulta | Statement | consulta | 语句 | SQL 文 |
| database | veritabanı | base de datos | Datenbank | banco de dados | 数据库 | データベース |
| row | satır | fila | Zeile | linha | 行 | 行 |
| header | header | header | Header | header | 头 | ヘッダー |
| base, head | base, head | base, head | base, head | base, head | base, head | base, head |
| accept | kabul etmek | aceptar | akzeptieren | aceitar | 接受 | 承認 |
| unstable | kararsız | inestable | instabil | instável | 不稳定 | 不安定 |
| Breaking | Breaking | Rompe | Breaking | Quebra | 破坏性 | 破壊的 |
| Warning | Uyarı | Aviso | Warnung | Aviso | 警告 | 警告 |
| Harmless | Zararsız | Inocuo | Harmlos | Inofensivo | 无害 | 無害 |

- Commands, flags, file names, field paths, table names, SQL and `null` are never translated.
- Turkish: a sentence never needs a suffix on a name or a number that comes from the data.
  "Status code", "body", "header" and "Breaking" stay English, as developers say them that way.
- Warnings and notes written by the Go side are shown as they are, in English.
- `?lang=xx` opens the report in that language. `?lang=en-XA` is a pseudo language to find texts that overflow or were not translated.

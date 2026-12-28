type Forms = Partial<Record<Intl.LDMLPluralRule, string>> & { other: string }

// Numbers and plural forms the way a language writes them. {n} is the number.
export function plurals(locale: string) {
  const rules = new Intl.PluralRules(locale)
  const numbers = new Intl.NumberFormat(locale)
  const num = (value: number) => numbers.format(value)
  const plural = (count: number, forms: Forms) => (forms[rules.select(count)] ?? forms.other).replaceAll('{n}', num(count))
  return { num, plural }
}

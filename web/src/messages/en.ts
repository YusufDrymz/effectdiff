import { plurals } from './plural'

const { num, plural } = plurals('en')
const differences = (count: number) => plural(count, { one: '{n} difference', other: '{n} differences' })

// Everything the page says, components contain no text of their own. The other
// languages have the type of this one, so a text they lack does not compile.
// {subject} is the field, table or header a finding is about.
export const en = {
  title: (different: number, all: number, ways: number) =>
    different === 0
      ? `${differences(ways)} in ${plural(all, { one: '{n} request', other: '{n} requests' })}`
      : `${num(different)} of ${plural(all, { one: '{n} request', other: '{n} requests' })} ${plural(different, { one: 'behaves', other: 'behave' })} differently, in ${plural(ways, { one: '{n} way', other: '{n} ways' })}`,
  titleSame: (all: number) => plural(all, { one: 'The request behaves the same', other: 'All {n} requests behave the same' }),
  nothingCompared: 'No request was compared',
  base: 'base',
  head: 'head',
  language: 'Language',
  severity: { breaking: 'Breaking', warning: 'Warning', info: 'Harmless' },
  request: (step: number) => `request ${step}`,
  more: (count: number) => `${num(count)} more`,
  copyAccept: 'copy accept command',
  copied: 'Copied. Fill in the reason and run it:',
  notCopied: 'Run this with a reason:',
  same: 'same',
  accepted: (count: number) => plural(count, { one: '{n} accepted difference', other: '{n} accepted differences' }),
  otherStatements: 'same result, other statements',
  quietNote: (note: string, status: string) => `${note}, ${status}`,
  sameRequests: (count: number) => plural(count, { one: '{n} request is the same', other: '{n} requests are the same' }),
  sameStatements: (count: number) => plural(count, { one: '{n} statement is the same', other: '{n} statements are the same' }),
  fold: 'fold',
  response: 'Response',
  notReached: 'not reached',
  bodyDiffers: 'with different content',
  late: 'after the response',
  stored: 'rows',
  times: (count: number) => `×${num(count)}`,
  timesLong: (count: number) => plural(count, { one: 'once', other: '{n} times' }),
  search: 'Filter requests',
  searchPlaceholder: 'Filter: path, field, table, SQL',
  nothingFound: (text: string) => `No request matches “${text}”.`,
  warnings: 'Good to know',
  unstableTitle: (count: number) =>
    plural(count, { one: '{n} unstable difference, not seen in every run', other: '{n} unstable differences, not seen in every run' }),
  unusedTitle: 'No longer needed in accepted.yaml',
  keys: 'Keys',
  close: 'Close',
  keyList: {
    next: 'next change or request',
    previous: 'previous one',
    enter: 'go to the request, or unfold it',
    accept: 'copy the command that accepts it',
    search: 'filter requests',
    help: 'this list',
  },

  live: {
    run: 'Run again',
    running: 'Comparing…',
    failed: 'The comparison failed. The result below is from before.',
    lost: 'effectdiff does not answer. Start "effectdiff ui" again and open the new link.',
    noResult: 'There is no result yet',
    accept: 'accept',
    acceptTitle: (count: number) => plural(count, { one: 'Accept this difference', other: 'Accept these {n} differences' }),
    acceptKey: 'accept it',
    reason: 'Why is it intended? This goes into accepted.yaml.',
    confirm: 'Accept',
    cancel: 'Cancel',
  },
  // What happened.
  kinds: {
    status: 'Status code changed',
    succeeds: 'A request that was refused works now',
    no_answer: 'There is no answer any more',
    stops: 'The scenario cannot go on',
    field_missing: '{subject} is gone',
    field_null: '{subject} is null now',
    field_type: '{subject} has a different type',
    field_new: '{subject} is new',
    value: '{subject} changed',
    list_length: '{subject} has a different number of elements',
    list_order: '{subject} is in a different order',
    body: 'The body changed',
    header_missing: '{subject} header is gone',
    header_new: '{subject} header is new',
    header: '{subject} header changed',
    identity: '{subject} points to another record',
    write_lost: '{subject} is not written any more',
    write_new: '{subject} is written now',
    write_changed: '{subject} is written differently',
    write_value: '{subject} changed',
    write_rows: '{subject} hits a different number of rows',
    repeated_query: 'A statement runs once per row',
    query_error: 'A statement fails now',
    tests: 'The tests of the project fail now',
    queries: 'Other statements, same result',
    column_new: '{subject} is a new column',
    call_lost: '{subject} is not called any more',
    call_new: '{subject} is called now',
    call_count: '{subject} is called more or less often',
    call_value: '{subject} changed',
  },
  // The same, said of a single place.
  placed: {
    field_missing: '{subject} is gone in the response',
    field_null: '{subject} is null now in the response',
    field_type: '{subject} has a different type in the response',
    field_new: '{subject} is new in the response',
    value: '{subject} changed in the response',
    list_length: '{subject} has a different number of elements in the response',
    list_order: '{subject} is in a different order in the response',
    identity: '{subject} points to another record in the database',
    write_value: '{subject} changed in the database',
    call_value: '{subject} is sent as another value',
  },
  // Stands for the subject when it is the response as a whole.
  whole: 'The response',
}

export type Messages = typeof en

import { describe, expect, it } from 'vitest'
import {
  csvToLots,
  guessCsvColumns,
  detectDelimiter,
  looksLikeHeader,
  lotsFileName,
  parseCsv,
  bidsNeeded,
  parseLotList,
  parseLotsFile,
  toLotsFile,
} from '../lotsFile'

const now = new Date(2026, 10, 21, 19, 30)

describe('LotsFile export and import', () => {
  it('round-trips a table', () => {
    const lots = [
      { name: 'Elden Ring', amount: 9000, type: 'games', pinned: true },
      { name: 'Frieren', amount: 0, lockedBp: 2550, links: [{ kind: 'mal', url: 'https://x' }] },
    ]
    const file = toLotsFile(
      { name: 'Friday', auctionType: 'custom:bg', typeLabel: 'Board games', lots },
      now,
    )
    expect(file).toMatchObject({
      format: 'auc.lots',
      version: 1,
      name: 'Friday',
      typeLabel: 'Board games',
    })
    const back = parseLotsFile(JSON.stringify(file))
    expect(back).toEqual({
      lots,
      issues: [],
      name: 'Friday',
      auctionType: 'custom:bg',
      typeLabel: 'Board games',
    })
  })

  it('names the file auc-lots-{slug}-{date}.json', () => {
    expect(lotsFileName('Friday games night!', now)).toBe(
      'auc-lots-friday-games-night-2026-11-21.json',
    )
    expect(lotsFileName('Пятница', now)).toBe('auc-lots-пятница-2026-11-21.json')
    expect(lotsFileName('', now)).toBe('auc-lots-auction-2026-11-21.json')
  })

  it.each([
    ['not json', 'json'],
    ['{"format":"other","version":1,"lots":[]}', 'format'],
    ['{"format":"auc.lots","version":2,"lots":[]}', 'version'],
    ['{"format":"auc.lots","version":1}', 'shape'],
    ['{"format":"auc.lots","version":1,"lots":[]}', 'empty'],
  ])('rejects %s', (text, code) => {
    expect(parseLotsFile(text)).toEqual({ lots: [], issues: [{ code }] })
  })

  it('reports bad lots by position and keeps the good ones', () => {
    const text = JSON.stringify({
      format: 'auc.lots',
      version: 1,
      lots: [
        { name: ' A ', amount: 5 },
        { name: '', amount: 1 },
        { name: 'B', amount: -1 },
        { name: 'C', amount: 1.5 },
      ],
    })
    expect(parseLotsFile(text)).toMatchObject({
      lots: [{ name: 'A', amount: 5 }],
      issues: [
        { line: 2, code: 'name' },
        { line: 3, code: 'amount' },
        { line: 4, code: 'amount' },
      ],
    })
  })
})

describe('pasted list', () => {
  it('reads name or name,amount per line', () => {
    expect(
      parseLotList('Elden Ring, 1 500\nHades II\n\n  Frieren ; 300 \nHades, Part II\nDune\t40')
        .lots,
    ).toEqual([
      { name: 'Elden Ring', amount: 1500 },
      { name: 'Hades II', amount: 0 },
      { name: 'Frieren', amount: 300 },
      { name: 'Hades, Part II', amount: 0 },
      { name: 'Dune', amount: 40 },
    ])
  })

  it('reads "," as a thousands separator in the amount (M26)', () => {
    expect(parseLotList('Hades, 1,000\nHades, Part II, 2,500\nDune; 1.000.000').lots).toEqual([
      { name: 'Hades', amount: 1000 },
      { name: 'Hades, Part II', amount: 2500 },
      { name: 'Dune', amount: 1_000_000 },
    ])
  })

  it('keeps numbers in names and never glues list items into one amount (review)', () => {
    expect(
      parseLotList('Warhammer 40,000, 500\nFinal Fantasy VII, 7, 100\nBlade Runner 2049; 1 000')
        .lots,
    ).toEqual([
      { name: 'Warhammer 40,000', amount: 500 },
      { name: 'Final Fantasy VII, 7', amount: 100 },
      { name: 'Blade Runner 2049', amount: 1000 },
    ])
  })

  it('refuses a line whose amount is not valid instead of folding it into the name (M26)', () => {
    expect(parseLotList('Game, 99999999999999999999\nGame, 1,5000')).toEqual({
      lots: [],
      issues: [
        { line: 1, code: 'amount' },
        { line: 2, code: 'amount' },
      ],
    })
  })

  it('flags lines without a name; empty input', () => {
    expect(parseLotList(',300').issues).toEqual([{ line: 1, code: 'name' }])
    expect(parseLotList('  \n ')).toEqual({ lots: [], issues: [{ code: 'empty' }] })
  })
})

describe('CSV', () => {
  it('parses RFC 4180 quoting, CRLF, BOM and a trailing newline', () => {
    const text = '﻿Name,Cost\r\n"Hades, II","1,500"\r\n"Say ""hi""",20\r\n'
    expect(parseCsv(text)).toEqual([
      ['Name', 'Cost'],
      ['Hades, II', '1,500'],
      ['Say "hi"', '20'],
    ])
  })

  it('handles newlines inside quotes and detects ; and tab', () => {
    expect(parseCsv('a;"b\nc";3\n')).toEqual([['a', 'b\nc', '3']])
    expect(detectDelimiter('a;b;c\n1,2;3')).toBe(';')
    expect(detectDelimiter('a\tb')).toBe('\t')
    expect(detectDelimiter('single')).toBe(',')
  })

  it('picks the name and cost columns, with or without a header', () => {
    const rows = parseCsv('id,title,points\n1,Elden Ring,9 000\n2,Frieren,\n3,,5\n4,Dune,abc')
    expect(looksLikeHeader(rows, 2)).toBe(true)
    expect(csvToLots(rows, { nameColumn: 1, costColumn: 2, header: true })).toEqual({
      lots: [
        { name: 'Elden Ring', amount: 9000 },
        { name: 'Frieren', amount: 0 },
      ],
      issues: [
        { line: 4, code: 'name' },
        { line: 5, code: 'amount' },
      ],
    })
    expect(csvToLots(rows, { nameColumn: 1, costColumn: null, header: false }).lots[0]).toEqual({
      name: 'title',
      amount: 0,
    })
  })
})

describe('guessed CSV columns', () => {
  const guess = (text: string) => guessCsvColumns(parseCsv(text))

  it.each([
    ['the header names them', 'id;name;amount\n1;Dune;300\n2;Alien;', 1, 2],
    ['the amounts come first', 'Points,Id,Title\n300,1,Dune', 2, 0],
    ['Russian', 'Сумма;№;Название\n300;1;Дюна', 2, 0],
    ['an id is never the amount', 'name;lot id\nDune;1', 0, null],
    ['"total" wins over "bids"', 'lot,bids,total points\nDune,3,300', 0, 2],
    ['amounts that are no numbers', 'id;name;amount\n1;Dune;300 pts', 1, 2],
  ])('%s', (_, text, nameColumn, costColumn) => {
    expect(guess(text)).toEqual({ nameColumn, costColumn, header: true })
  })

  it('without a header: the first text and the last numbers', () => {
    expect(guess('1;Dune;300\n2;Alien;200')).toEqual({
      nameColumn: 1,
      costColumn: 2,
      header: false,
    })
    // A lot may be called like a header.
    expect(guess('Total;300\nName;200')).toEqual({ nameColumn: 0, costColumn: 1, header: false })
    expect(guess('Dune\nAlien')).toEqual({ nameColumn: 0, costColumn: null, header: false })
  })
})

describe('names the server refuses', () => {
  const bad = ['Du\u0000ne', 'Du\u0007ne', 'Du\u0085ne', '\u202eenuD', 'Du\u2066ne', '\u200b\u00ad']

  it.each(bad.map((name) => [JSON.stringify(name), name]))('%s is a problem line', (_, name) => {
    const problem = { lots: [{ name: 'Alien', amount: 1 }], issues: [{ line: 2, code: 'name' }] }
    expect(parseLotList(`Alien,1\n${name},300`)).toEqual(problem)
    const rows = parseCsv(`Alien,1\n${name},300`)
    expect(csvToLots(rows, { nameColumn: 0, costColumn: 1, header: false })).toEqual(problem)
    const file = {
      format: 'auc.lots',
      version: 1,
      name,
      lots: [
        { name: 'Alien', amount: 1 },
        { name, amount: 300 },
      ],
    }
    // The table's own name is sent too, as the source.
    expect(parseLotsFile(JSON.stringify(file))).toEqual(problem)
  })

  it('keeps joined emoji and collapses line breaks in a quoted cell', () => {
    expect(parseLotList('👩‍🚀 Dune').lots[0]?.name).toBe('👩‍🚀 Dune')
    const rows = parseCsv('"Dune\nPart\tTwo",5')
    const { lots } = csvToLots(rows, { nameColumn: 0, costColumn: 1, header: false })
    expect(lots[0]?.name).toBe('Dune Part Two')
  })
})

describe('import safety', () => {
  it('keeps only http(s) links and reports the dropped ones as warnings', () => {
    const text = JSON.stringify({
      format: 'auc.lots',
      version: 1,
      lots: [
        {
          name: 'A',
          amount: 1,
          links: [
            { kind: 'steam', url: 'https://store.steampowered.com/app/1' },
            { kind: 'x', url: 'javascript:alert(1)' },
            { kind: 'y', url: 'data:text/html,hi' },
          ],
        },
        { name: 'B', amount: 2, links: [{ kind: 'imdb', url: 'http://imdb.com/title/tt1' }] },
      ],
    })
    const result = parseLotsFile(text)
    expect(result.lots.map((l) => l.links?.map((k) => k.url))).toEqual([
      ['https://store.steampowered.com/app/1'],
      ['http://imdb.com/title/tt1'],
    ])
    expect(result.issues).toEqual([{ line: 1, code: 'link', warning: true }])
  })

  it('keeps locked shares below 100 % in total (M26)', () => {
    const text = JSON.stringify({
      format: 'auc.lots',
      version: 1,
      name: 'x',
      auctionType: 'games',
      lots: [
        { name: 'A', amount: 1, lockedBp: 6000 },
        { name: 'B', amount: 1, lockedBp: 4000 },
        { name: 'C', amount: 1, lockedBp: 3999 },
      ],
    })
    const result = parseLotsFile(text)
    expect(result.lots.map((l) => l.lockedBp)).toEqual([6000, undefined, 3999])
    expect(result.issues).toEqual([{ line: 2, code: 'locked', warning: true }])
  })

  it('checks links as the server does: kind, host, characters, count (M26)', () => {
    const many = Array.from({ length: 12 }, (_, i) => ({ kind: 'web', url: `https://e.com/${i}` }))
    const text = JSON.stringify({
      format: 'auc.lots',
      version: 1,
      name: 'x',
      auctionType: 'games',
      lots: [
        {
          name: 'A',
          amount: 1,
          links: [
            { kind: 'Steam!', url: 'https://store.steampowered.com' },
            { kind: 'web', url: 'https://:80' },
            { kind: 'web', url: 'https://e.com/a b' },
            { kind: 'web', url: 'https://e.com/\u202e' },
            { kind: 'steam', url: 'https://store.steampowered.com/app/1' },
          ],
        },
        { name: 'B', amount: 1, links: many },
      ],
    })
    const result = parseLotsFile(text)
    expect(result.lots[0]?.links).toEqual([
      { kind: 'steam', url: 'https://store.steampowered.com/app/1' },
    ])
    expect(result.lots[1]?.links).toHaveLength(10)
    expect(result.issues).toEqual([
      { line: 1, code: 'link', warning: true },
      { line: 2, code: 'link', warning: true },
    ])
  })

  it('a lot above one bid’s maximum survives export → import, up to MaxBids × MaxBidAmount', () => {
    const big = 10_000 * 1_000_000_000
    const file = toLotsFile(
      {
        name: 'Big',
        auctionType: 'games',
        lots: [
          { name: 'Huge', amount: big },
          { name: 'Large', amount: 5_000_000_000 },
        ],
      },
      now,
    )
    const result = parseLotsFile(JSON.stringify(file))
    expect(result.issues).toEqual([])
    expect(result.lots.map((l) => l.amount)).toEqual([big, 5_000_000_000])
    const over = parseLotsFile(
      JSON.stringify({ ...file, lots: [{ name: 'Too much', amount: big + 1 }] }),
    )
    expect(over.issues).toEqual([{ line: 1, code: 'amount' }])
    expect(parseLotList('Huge, 5 000 000 000').lots).toEqual([
      { name: 'Huge', amount: 5_000_000_000 },
    ])
  })

  it('checks against the auction’s bid cap and the locks already in the table (review)', () => {
    const file = (lots: unknown[]) =>
      JSON.stringify({ format: 'auc.lots', version: 1, name: 'x', auctionType: 'games', lots })
    const capped = parseLotsFile(
      file([
        { name: 'A', amount: 100 * 1_000_000_000 },
        { name: 'B', amount: 100 * 1_000_000_000 + 1 },
      ]),
      { maxBids: 100 },
    )
    expect(capped.lots.map((l) => l.name)).toEqual(['A'])
    expect(capped.issues).toEqual([{ line: 2, code: 'amount' }])
    const locks = parseLotsFile(file([{ name: 'A', amount: 1, lockedBp: 4000 }]), {
      lockedBase: 6000,
    })
    expect(locks.lots[0]?.lockedBp).toBeUndefined()
    expect(locks.issues).toEqual([{ line: 1, code: 'locked', warning: true }])
    expect(
      bidsNeeded([
        { name: 'A', amount: 0 },
        { name: 'B', amount: 2_500_000_000 },
      ]),
    ).toBe(3)
  })
})

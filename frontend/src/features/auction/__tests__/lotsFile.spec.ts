import { describe, expect, it } from 'vitest'
import {
  csvToLots,
  detectDelimiter,
  looksLikeHeader,
  lotsFileName,
  parseCsv,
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
})

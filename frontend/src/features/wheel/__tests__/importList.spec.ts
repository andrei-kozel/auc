import { describe, expect, it } from 'vitest'
import { MaxBidAmount, MaxWheelItems } from '@/shared/api/contract'
import { cleanWheelName, parseWheelCsv, parseWheelFile, parseWheelText } from '../importList'

describe('parseWheelText', () => {
  it('reads name,amount lines; the amount defaults to 1', () => {
    expect(parseWheelText('Alice,5\nBob\r\nCarol,10\n\n  Dave ; 2 \n')).toEqual({
      items: [
        { name: 'Alice', amount: 5 },
        { name: 'Bob', amount: 1 },
        { name: 'Carol', amount: 10 },
        { name: 'Dave', amount: 2 },
      ],
      issues: [],
      overflow: 0,
    })
  })

  it('keeps commas in names when no amount follows', () => {
    expect(parseWheelText('Hades, Part II\nDune, Part Two,300\nEve,').items).toEqual([
      { name: 'Hades, Part II', amount: 1 },
      { name: 'Dune, Part Two', amount: 300 },
      { name: 'Eve', amount: 1 },
    ])
  })

  it('accepts tabs, grouped thousands and a BOM; collapses whitespace', () => {
    expect(parseWheelText('\ufeffBig   one\t1 500\nquoted ;"2"').items).toEqual([
      { name: 'Big one', amount: 1500 },
      { name: 'quoted ;"2"', amount: 1 },
    ])
  })

  it('reports bad names and amounts by line', () => {
    const result = parseWheelText(
      `ok,1\nzero,0\nneg,-3\nhuge,${MaxBidAmount + 1}\n,5\nbad\u202eName,1`,
    )
    expect(result.items).toEqual([{ name: 'ok', amount: 1 }])
    expect(result.issues).toEqual([
      { line: 2, code: 'amount' },
      { line: 3, code: 'amount' },
      { line: 4, code: 'amount' },
      { line: 5, code: 'name' },
      { line: 6, code: 'name' },
    ])
  })

  it('stops at the item cap and counts the rest', () => {
    const lines = Array.from({ length: MaxWheelItems + 3 }, (_, i) => `p${i}`).join('\n')
    const result = parseWheelText(lines)
    expect(result.items).toHaveLength(MaxWheelItems)
    expect(result.overflow).toBe(3)
    expect(parseWheelText('a\nb\nc', 2).overflow).toBe(1)
  })
})

describe('parseWheelCsv', () => {
  it('reads quoted fields, a header row and semicolons', () => {
    const csv = 'name;amount\n"Smith, John";3\nBob;\n"Say ""hi""";7\n'
    expect(parseWheelCsv(csv).items).toEqual([
      { name: 'Smith, John', amount: 3 },
      { name: 'Bob', amount: 1 },
      { name: 'Say "hi"', amount: 7 },
    ])
  })

  it('has no header when the first row has a number', () => {
    expect(parseWheelCsv('Alice,5\nBob,6').items).toHaveLength(2)
  })

  it('picks the parser by extension', () => {
    expect(parseWheelFile('list.CSV', '"a,b",2').items).toEqual([{ name: 'a,b', amount: 2 }])
    // A quoted CSV field may span lines; the line parser reads one item per line.
    expect(parseWheelFile('list.csv', '"a\nb",2').items).toEqual([{ name: 'a b', amount: 2 }])
    expect(parseWheelFile('list.txt', '"a\nb",2').items).toEqual([
      { name: '"a', amount: 1 },
      { name: 'b"', amount: 2 },
    ])
  })
})

describe('cleanWheelName', () => {
  it('refuses empty, invisible-only, control characters and over-long names', () => {
    expect(cleanWheelName('  a  b ')).toBe('a b')
    expect(cleanWheelName('\u200b\u200b')).toBeUndefined()
    expect(cleanWheelName('a\u0000b')).toBeUndefined()
    expect(cleanWheelName('x'.repeat(201))).toBeUndefined()
    expect(cleanWheelName('x'.repeat(200))).toHaveLength(200)
  })
})

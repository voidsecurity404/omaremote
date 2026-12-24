// Reads Claude Code's screen: whether it is working, and the question it is
// asking, so that big buttons can stand in for its small numbered list.

export interface AskOption {
  label: string
  hint: string
  /** The number in front of it, 0 for none. */
  n: number
  /** Ticked or not, where several can be picked. */
  checked?: boolean
}

export interface Ask {
  title: string
  /** What it is about: the command to run, the text to write. */
  detail: string
  options: AskOption[]
  /** The option the ❯ stands at. */
  at: number
  /** Enter takes a choice, not its number: a digit would be typed as text. */
  enter: boolean
}

export interface ClaudeScreen { working: boolean; ask: Ask | null }

const CURSOR = /^(\s*)❯ (?=\s*\S)/
const RULE = /^\s*[─━═╌▔▁]{4,}/
const indent = (l: string) => l.length - l.trimStart().length

/** lines: the rows on the screen, from the top. */
export function readScreen(lines: string[]): ClaudeScreen {
  const rows = lines.map(l => l.trimEnd())
  while (rows.length && !rows[rows.length - 1]) rows.pop()
  // The last lines say which keys work now; narrow screens break them.
  let foot = rows.length
  while (foot > 0 && rows.length - foot < 4 && rows[foot - 1].trim()) foot--
  const footer = rows.slice(foot).join(' ').replace(/\s+/g, ' ')
  if (!/esc to cancel/i.test(rows.slice(-3).join(' ').replace(/\s+/g, ' '))) {
    return { working: /esc to interrupt/i.test(footer), ask: null }
  }

  let cur = rows.length - 1
  while (cur >= 0 && !CURSOR.test(rows[cur]) && !RULE.test(rows[cur])) cur--
  if (cur < 0 || RULE.test(rows[cur])) return { working: false, ask: null }
  const col = CURSOR.exec(rows[cur])![1].length + 2 // where the options' text begins
  const text = (i: number) => (i === cur ? rows[i].replace('❯', ' ') : rows[i])

  // The block of options around the cursor: everything indented that far.
  let from = cur
  while (from > 0 && text(from - 1).trim() && indent(text(from - 1)) >= col) from--
  let to = cur
  while (to + 1 < rows.length && text(to + 1).trim() && indent(text(to + 1)) >= col) to++

  const options: AskOption[] = []
  let at = 0
  for (let i = from; i <= to; i++) {
    const l = text(i)
    // Under a list of ticks, "Submit" stands in line with "[ ]".
    const submit = indent(l) === col + 3 && options.some(o => o.checked !== undefined)
    if (indent(l) > col && !submit) {
      const last = options[options.length - 1]
      if (last) last.hint = `${last.hint} ${l.trim()}`.trim()
      continue
    }
    if (i === cur) at = options.length
    const m = /^(?:(\d{1,2})\.\s+)?(?:\[(.)\]\s+)?(.*)$/.exec(l.trim())!
    const [label, ...rest] = m[3].split(/\s{2,}/)
    const o: AskOption = { label, hint: rest.join(' '), n: Number(m[1] ?? 0) }
    if (m[2] !== undefined) o.checked = m[2] !== ' '
    options.push(o)
  }
  // The question: the lines right above, up to a rule or an empty line.
  const title: string[] = []
  let top = from - 1
  for (; top >= 0 && title.length < 4; top--) {
    const l = rows[top].trim()
    if (!l) {
      if (title.length) break
      continue
    }
    if (RULE.test(l)) break
    title.unshift(l)
  }
  // And what stands between it and the line that parts it from the talk.
  const detail: string[] = []
  for (; top >= 0 && !/^\s*[─━═▔]{4,}/.test(rows[top]); top--) if (!RULE.test(rows[top])) detail.unshift(rows[top])
  const left = Math.min(...detail.filter(l => l).map(indent))
  const about = detail.map(l => l.slice(left)).join('\n').replace(/\n\s*\n/g, '\n').trim()
  return { working: false, ask: { title: title.join(' '), detail: about, options, at, enter: /enter to (save|submit)/i.test(footer) } }
}

/** Two readings show the same question (the cursor may have moved). */
export function sameAsk(a: Ask | null, b: Ask | null): boolean {
  return !!a && !!b && a.title === b.title && a.detail === b.detail && a.options.length === b.options.length && a.options.every((o, i) => o.label === b.options[i].label)
}

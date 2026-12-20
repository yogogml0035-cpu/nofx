/**
 * MessageRenderer — markdown-to-JSX renderer for agent chat messages.
 * Supports: headers, bold, italic, inline code, code blocks, lists, links, HR.
 */

// Inline formatting: bold, italic, code, links
export function renderInline(text: string): (string | JSX.Element)[] {
  const parts = text.split(
    /(```[\s\S]*?```|`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[([^\]]+)\]\(([^)]+)\))/g
  )
  const result: (string | JSX.Element)[] = []

  for (let i = 0; i < parts.length; i++) {
    const part = parts[i]
    if (!part) continue

    if (part.startsWith('`') && part.endsWith('`') && !part.startsWith('```')) {
      result.push(
        <code
          key={i}
          className="rounded-[5px] border border-[#dae4ff] bg-[#edf2ff] px-1.5 py-0.5 font-mono text-[0.88em] text-[#204bc4]"
        >
          {part.slice(1, -1)}
        </code>
      )
    } else if (part.startsWith('**') && part.endsWith('**')) {
      result.push(
        <strong key={i} className="font-semibold">
          {part.slice(2, -2)}
        </strong>
      )
    } else if (
      part.startsWith('*') &&
      part.endsWith('*') &&
      !part.startsWith('**')
    ) {
      result.push(
        <em key={i} className="italic">
          {part.slice(1, -1)}
        </em>
      )
    } else if (part.match(/^\[([^\]]+)\]\(([^)]+)\)$/)) {
      const match = part.match(/^\[([^\]]+)\]\(([^)]+)\)$/)
      if (match) {
        const href = match[2]
        // Only allow http/https links to prevent javascript: XSS
        const safeHref = /^https?:\/\//i.test(href) ? href : '#'
        result.push(
          <a
            key={i}
            href={safeHref}
            target="_blank"
            rel="noopener noreferrer"
            className="text-nofx-gold underline underline-offset-2"
          >
            {match[1]}
          </a>
        )
      }
    } else {
      result.push(part)
    }
  }

  return result
}

// Enhanced markdown renderer: headers, bold, italic, code, lists, links
export function renderMessageContent(text: string) {
  const lines = text.split('\n')
  const elements: JSX.Element[] = []
  let inCodeBlock = false
  let codeContent = ''

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]

    // Code block toggle
    if (line.startsWith('```')) {
      if (inCodeBlock) {
        elements.push(
          <pre
            key={`code-${i}`}
            className="my-2 overflow-x-auto rounded-[10px] border border-[var(--line)] bg-[#f8faff] px-3.5 py-3 font-mono text-xs leading-relaxed text-nofx-text"
          >
            {codeContent.trim()}
          </pre>
        )
        codeContent = ''
        inCodeBlock = false
      } else {
        inCodeBlock = true
      }
      continue
    }

    if (inCodeBlock) {
      codeContent += (codeContent ? '\n' : '') + line
      continue
    }

    // Headers
    if (line.startsWith('### ')) {
      elements.push(
        <div
          key={i}
          className="my-3 text-sm font-bold tracking-tight text-nofx-text"
        >
          {renderInline(line.slice(4))}
        </div>
      )
      continue
    }
    if (line.startsWith('## ')) {
      elements.push(
        <div
          key={i}
          className="mb-1.5 mt-3.5 text-[15px] font-bold tracking-tight text-nofx-text"
        >
          {renderInline(line.slice(3))}
        </div>
      )
      continue
    }
    if (line.startsWith('# ')) {
      elements.push(
        <div
          key={i}
          className="mb-2 mt-4 text-base font-bold tracking-tight text-nofx-text"
        >
          {renderInline(line.slice(2))}
        </div>
      )
      continue
    }

    // Bullet lists
    if (line.match(/^[-•*]\s/)) {
      elements.push(
        <div key={i} className="flex gap-2 py-0.5 leading-relaxed">
          <span className="mt-[7px] shrink-0 text-[8px] text-nofx-gold">●</span>
          <span>{renderInline(line.replace(/^[-•*]\s/, ''))}</span>
        </div>
      )
      continue
    }

    // Numbered lists
    if (line.match(/^\d+\.\s/)) {
      const num = line.match(/^(\d+)\./)?.[1]
      elements.push(
        <div key={i} className="flex gap-2 py-0.5 leading-relaxed">
          <span className="min-w-4 shrink-0 font-mono text-xs font-semibold text-nofx-text-muted">
            {num}.
          </span>
          <span>{renderInline(line.replace(/^\d+\.\s/, ''))}</span>
        </div>
      )
      continue
    }

    // Horizontal rule
    if (line.match(/^---+$/)) {
      elements.push(
        <hr key={i} className="my-3 border-t border-[var(--line)]" />
      )
      continue
    }

    // Empty line → small gap
    if (line.trim() === '') {
      elements.push(<div key={i} className="h-1.5" />)
      continue
    }

    // Regular paragraph
    elements.push(
      <div key={i} className="py-px leading-7">
        {renderInline(line)}
      </div>
    )
  }

  return elements
}

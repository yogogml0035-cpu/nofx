import '@/components/ui/test-dom'
import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { renderMessageContent } from './MessageRenderer'

const SAMPLE_MARKDOWN = [
  '## 核对结论 Summary',
  '',
  '自由回答：Gate 主账户由「长线」占用，同一账户只能运行一名交易员。**结果待核实**，先核对 0.64 / 1.285。',
  '',
  '- 保留 *斜体* 与 `position_side`',
  '- Second bullet keeps English verbatim',
  '',
  '1. 第一步 Check `fill_price`',
  '2. 第二步 Do not resend',
  '',
  '```text',
  'const ratio = 0.64 / 1.285',
  '```',
].join('\n')

describe('MessageRenderer free-form fidelity and semantic tokens', () => {
  it('keeps textContent byte-identical and markdown structure intact when outer language changes', () => {
    const { container, rerender } = render(
      <div data-testid="free-body" lang="zh">
        {renderMessageContent(SAMPLE_MARKDOWN)}
      </div>
    )
    const before = container.textContent
    expect(before).toContain(
      '自由回答：Gate 主账户由「长线」占用，同一账户只能运行一名交易员。'
    )
    expect(container.querySelector('strong')?.textContent).toBe('结果待核实')
    expect(container.querySelectorAll('code').length).toBeGreaterThanOrEqual(2)
    expect(container.querySelector('pre')?.textContent).toContain(
      'const ratio = 0.64 / 1.285'
    )
    expect(container.querySelector('em')?.textContent).toBe('斜体')
    expect(container.querySelectorAll('div').length).toBeGreaterThan(5)

    rerender(
      <div data-testid="free-body" lang="en">
        {renderMessageContent(SAMPLE_MARKDOWN)}
      </div>
    )
    expect(container.textContent).toBe(before)
    expect(container.querySelector('strong')?.textContent).toBe('结果待核实')
    expect(container.querySelector('pre')?.textContent).toContain(
      'const ratio = 0.64 / 1.285'
    )

    rerender(
      <div data-testid="free-body" lang="zh">
        {renderMessageContent(SAMPLE_MARKDOWN)}
      </div>
    )
    expect(container.textContent).toBe(before)
  })

  it('uses T01 semantic color tokens with zero hex or legacy alias classes while keeping safe links', () => {
    const md = [
      '### 标题',
      '',
      '行内 `code` 与 [外部链接](https://example.com/docs) 与 [危险链接](javascript:alert(1))。',
      '',
      '- 列表项',
      '',
      '```',
      'code block',
      '```',
    ].join('\n')
    const { container } = render(<div>{renderMessageContent(md)}</div>)
    const html = container.innerHTML
    for (const forbidden of [
      'bg-[#',
      'text-[#',
      'border-[#',
      'border-[var(',
      'bg-[var(',
    ]) {
      expect(html).not.toContain(forbidden)
    }
    expect(html).toContain('text-primary')
    expect(html).toContain('text-foreground')
    const links = container.querySelectorAll('a')
    expect(links).toHaveLength(2)
    expect(links[0].getAttribute('href')).toBe('https://example.com/docs')
    expect(links[1].getAttribute('href')).toBe('#')
  })
})

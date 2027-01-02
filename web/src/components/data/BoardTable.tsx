import type { ReactNode } from 'react'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'
import { FetchError } from './FetchError'
import { HelpTip } from './HelpTip'

interface BoardHelp {
  desc: string
  signal: string
}

interface BoardTableProps {
  title: string
  loading: boolean
  error: string | null
  lastSuccessAt: Date | null
  columns: Array<{ key: string; label: string; align?: 'left' | 'right' }>
  rows: Array<Record<string, ReactNode>>
  emptyText?: string
  actions?: ReactNode
  scrollable?: boolean
  help?: BoardHelp
}

// 通用榜单表：列配置驱动 + 卡头 actions/help + 可选限高滚动 sticky 表头
// th / td / tr 的字号、内边距与行线沿用 index.css 的全局表格规则
export function BoardTable({
  title,
  loading,
  error,
  lastSuccessAt,
  columns,
  rows,
  emptyText,
  actions,
  scrollable = true,
  help,
}: BoardTableProps) {
  const { language } = useLanguage()

  return (
    <div className="data-card">
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <h3 className="text-[15px] font-semibold text-foreground">{title}</h3>
          {help && (
            <HelpTip label={title}>
              <p>{help.desc}</p>
              <p>{help.signal}</p>
            </HelpTip>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {error && <FetchError lastSuccessAt={lastSuccessAt} />}
          {actions}
        </div>
      </div>

      {loading ? (
        <div className="py-6 text-center text-xs text-muted-foreground">
          {t('dataPage.loading', language)}
        </div>
      ) : error ? (
        <div className="py-6 text-center font-mono text-xs text-foreground">
          {error}
        </div>
      ) : rows.length === 0 ? (
        <div className="py-6 text-center text-xs text-muted-foreground">
          {emptyText || t('dataPage.noData', language)}
        </div>
      ) : (
        <div
          className={
            scrollable ? 'max-h-[480px] overflow-auto' : 'overflow-x-auto'
          }
        >
          <table className="w-full text-xs">
            <thead>
              <tr>
                {columns.map((col) => (
                  <th
                    key={col.key}
                    className={`sticky top-0 z-10 bg-card px-2.5 py-2 text-xs font-medium text-muted-foreground normal-case tracking-normal whitespace-nowrap ${
                      col.align === 'right' ? 'text-right' : 'text-left'
                    }`}
                  >
                    {col.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, i) => (
                <tr key={i} className="text-foreground">
                  {columns.map((col) => (
                    <td
                      key={col.key}
                      className={`font-mono px-2.5 py-2 whitespace-nowrap ${
                        col.align === 'right' ? 'text-right' : 'text-left'
                      }`}
                    >
                      {row[col.key]}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

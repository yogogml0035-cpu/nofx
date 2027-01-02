import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/react'
import {
  Table,
  TableBody,
  TableCaption,
  TableCell,
  TableFooter,
  TableHead,
  TableHeader,
  TableRow,
} from './table'

afterEach(cleanup)

describe('Table', () => {
  it('exposes table role, caption name, column headers, and cells', () => {
    render(
      <Table>
        <TableCaption>持仓保护覆盖表</TableCaption>
        <TableHeader>
          <TableRow>
            <TableHead>合约</TableHead>
            <TableHead>止盈覆盖数量</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow>
            <TableCell>ETHUSDT</TableCell>
            <TableCell>0.64 / 1.285</TableCell>
          </TableRow>
        </TableBody>
        <TableFooter>
          <TableRow>
            <TableCell>合计 1 仓</TableCell>
            <TableCell>部分止盈</TableCell>
          </TableRow>
        </TableFooter>
      </Table>
    )

    const table = screen.getByRole('table', { name: '持仓保护覆盖表' })
    expect(
      within(table).getByRole('columnheader', { name: '合约' })
    ).toBeInTheDocument()
    expect(
      within(table).getByRole('columnheader', { name: '止盈覆盖数量' })
    ).toBeInTheDocument()
    expect(
      within(table).getByRole('cell', { name: '0.64 / 1.285' })
    ).toBeInTheDocument()
    expect(screen.getByText('部分止盈')).toBeInTheDocument()
  })

  it('exposes busy loading state and empty-state message through table semantics', () => {
    render(
      <Table aria-label="持仓列表" aria-busy="true">
        <TableBody>
          <TableRow>
            <TableCell colSpan={2}>加载持仓中</TableCell>
          </TableRow>
        </TableBody>
      </Table>
    )

    expect(screen.getByRole('table', { name: '持仓列表' })).toHaveAttribute(
      'aria-busy',
      'true'
    )
    expect(screen.getByRole('cell', { name: '加载持仓中' })).toHaveAttribute(
      'colspan',
      '2'
    )
  })
})

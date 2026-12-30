import './test-dom'
import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from './card'

afterEach(cleanup)

describe('Card', () => {
  it('renders header, description, content, and footer actions together', () => {
    render(
      <Card>
        <CardHeader>
          <CardTitle>Alpha 交易员</CardTitle>
          <CardDescription>已停止决策</CardDescription>
        </CardHeader>
        <CardContent>总净值 12,400 USDT</CardContent>
        <CardFooter>
          <button type="button">查看详情</button>
        </CardFooter>
      </Card>
    )

    expect(screen.getByText('Alpha 交易员')).toBeInTheDocument()
    expect(screen.getByText('已停止决策')).toBeInTheDocument()
    expect(screen.getByText('总净值 12,400 USDT')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '查看详情' })).toBeInTheDocument()
  })
})

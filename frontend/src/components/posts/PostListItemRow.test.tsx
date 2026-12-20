import '@testing-library/jest-dom'
import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { renderWithProviders } from '@/test/utils'
import { buildPostUrl } from '@/utils/url'
import type { PostListItem } from '@/types/posts'
import { PostListItemRow } from './PostListItemRow'

const markdownPost: PostListItem = {
  id: 1,
  qid: 'p-qid-1',
  title: 'Release notes',
  created_at: '2024-01-01T12:00:00Z',
  kind: 'markdown',
}

const emailPost: PostListItem = {
  id: 2,
  qid: 'p-qid-2',
  title: 'Weekly alert',
  created_at: '2024-01-02T13:00:00Z',
  kind: 'email',
  sender_name: 'Grafana',
  sender_address: 'alerts@grafana.example.com',
}

describe('PostListItemRow', () => {
  it('renders a markdown post without badge or sender line', () => {
    renderWithProviders(<PostListItemRow post={markdownPost} />)
    const link = screen.getByRole('link', { name: 'Release notes' })
    expect(screen.queryByText('Email')).not.toBeInTheDocument()
    expect(screen.queryByText(/^from /)).not.toBeInTheDocument()
    expect(link).toHaveAccessibleName('Release notes')
  })

  it('renders an email post with badge, link and sender line', () => {
    renderWithProviders(<PostListItemRow post={emailPost} />)
    expect(screen.getByText('Email')).toBeInTheDocument()
    const link = screen.getByRole('link', { name: 'Weekly alert' })
    expect(link).toHaveAttribute('href', buildPostUrl('p-qid-2'))
    expect(link).toHaveAttribute('target', '_blank')
    expect(screen.getByText('from Grafana')).toBeInTheDocument()
  })

  it('falls back to the sender address when sender_name is empty', () => {
    renderWithProviders(
      <PostListItemRow post={{ ...emailPost, sender_name: '' }} />,
    )
    expect(
      screen.getByText('from alerts@grafana.example.com'),
    ).toBeInTheDocument()
  })

  it('renders the badge without a sender line when no sender exists', () => {
    renderWithProviders(
      <PostListItemRow
        post={{
          ...emailPost,
          sender_name: undefined,
          sender_address: undefined,
        }}
      />,
    )
    expect(screen.getByText('Email')).toBeInTheDocument()
    expect(screen.queryByText(/^from /)).not.toBeInTheDocument()
  })
})

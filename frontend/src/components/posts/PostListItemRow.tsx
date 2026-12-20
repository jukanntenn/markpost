'use client'

import { useTranslations } from 'next-intl'
import { buildPostUrl } from '@/utils/url'
import { formatToLocalTime } from '@/utils/time'
import type { PostListItem } from '@/types/posts'
import { Badge } from '@/components/ui/badge'

interface PostListItemRowProps {
  post: PostListItem
  className?: string
  showSeconds?: boolean
}

export function PostListItemRow({
  post,
  className,
  showSeconds = true,
}: PostListItemRowProps) {
  const t = useTranslations('posts')
  const sender = post.sender_name || post.sender_address

  const titleLink = (
    <a
      href={buildPostUrl(post.qid)}
      target="_blank"
      rel="noopener noreferrer"
      className="truncate text-sm font-medium text-primary underline-offset-4 hover:underline"
    >
      {post.title}
    </a>
  )

  return (
    <li className={className ?? 'py-3'}>
      <div className="flex flex-col gap-1 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
        {post.kind === 'email' ? (
          <div className="flex min-w-0 items-center gap-2">
            <Badge variant="secondary" className="px-2 py-0.5">
              {t('kind.email')}
            </Badge>
            {titleLink}
          </div>
        ) : (
          titleLink
        )}
        <span className="shrink-0 text-xs text-muted-foreground">
          {formatToLocalTime(post.created_at, { includeSeconds: showSeconds })}
        </span>
      </div>
      {post.kind === 'email' && sender && (
        <p className="text-xs text-muted-foreground">
          {t('emailFrom', { sender })}
        </p>
      )}
    </li>
  )
}

import type { Paginated } from './pagination'

export type PostKind = 'markdown' | 'email'

export interface PostListItem {
  id: number
  qid: string
  title: string
  created_at: string
  kind: PostKind
  // Present on email posts only.
  sender_name?: string
  sender_address?: string
}

export type PostsPaginatedResponse = Paginated<PostListItem>

export interface CreateTestPostRequest {
  title: string
  body: string
}

export interface CreateTestPostResponse {
  id: string
}

export interface AdminPost {
  qid: string
  title: string
  user_id: number
  username: string
  created_at: string
}

export type AdminPostsResponse = Paginated<AdminPost>

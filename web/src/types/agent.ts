import type {
  ActionProposal,
  AgentToolCallTrace,
  AgentToolState,
  ManualAccountChoice,
  ManualAccountClarification,
  MessageActionProposal,
  WorkspaceFocusContext,
} from './workspace'

export interface AgentStep {
  id: string
  label: string
  status: 'planning' | 'pending' | 'running' | 'completed' | 'replanned'
  detail?: string
}

export type AgentTaskConnectionState =
  | 'idle'
  | 'connecting'
  | 'streaming'
  | 'reconnecting'
  | 'interrupted'
  | 'cancel_pending'
  | 'terminal'

export interface AgentMessage {
  id: string
  role: 'user' | 'bot'
  text: string
  time: string
  streaming?: boolean
  steps?: AgentStep[]
  toolCalls?: AgentToolCallTrace[]
  proposals?: MessageActionProposal[]
  accountClarifications?: ManualAccountClarification[]
  taskId?: string
  sessionVersion?: number
  lastSeq?: number
  taskState?: AgentTaskState
  terminalReason?: string
  completedAt?: string
  connectionState?: AgentTaskConnectionState
  cancelPending?: boolean
  errorText?: string
}

export type AgentTaskState =
  | 'queued'
  | 'running'
  | 'completed'
  | 'failed'
  | 'interrupted'
  | 'cancelled'

export interface AgentTaskSummary {
  task_id: string
  state: AgentTaskState
  terminal_reason?: string
  terminal_committed_at?: string
  session_version: number
  cancel_requested: boolean
  last_seq: number
  model_id: string
  created_at: string
  updated_at: string
}

export interface AgentSessionResponse {
  session_version: number
  channel: string
  tasks: AgentTaskSummary[]
  pending_proposals?: ActionProposal[]
  recent_proposals?: ActionProposal[]
}

export interface AgentTaskEvent {
  task_id: string
  seq: number
  attempt: number
  source_seq: number
  type: string
  payload: string
  size_bytes: number
  created_at: string
}

export interface AgentTaskSnapshotStep {
  seq: number
  type: string
}

export interface AgentTaskSnapshotTool {
  seq: number
  call_id: string
  kind: string
  state: AgentToolState
  target_label?: string
  account_choices?: ManualAccountChoice[]
}

export interface AgentTaskSnapshot {
  task_id: string
  state: AgentTaskState
  terminal_reason?: string
  text: string
  steps?: AgentTaskSnapshotStep[]
  tools?: AgentTaskSnapshotTool[]
  proposals?: Array<{ proposal_id: string }>
  prompt_tokens: number
  completion_tokens: number
  event_count: number
  last_seq: number
}

export interface AgentTaskEventsResponse {
  task_id: string
  session_version: number
  state: AgentTaskState
  terminal_reason?: string
  terminal_committed_at?: string
  cancel_requested: boolean
  last_seq: number
  snapshot_seq: number
  resume_from: number
  snapshot?: AgentTaskSnapshot | null
  events: AgentTaskEvent[]
}

export type AgentTaskStreamFrame =
  | {
      type: 'snapshot'
      task_id: string
      session_version: number
      seq: number
      state: AgentTaskState
      terminal_reason?: string
      terminal_committed_at?: string
      snapshot: AgentTaskSnapshot
    }
  | {
      type: 'event'
      session_version: number
      event: AgentTaskEvent
    }
  | {
      type: 'terminal'
      task_id: string
      session_version: number
      seq: number
      state: AgentTaskState
      terminal_reason?: string
      terminal_committed_at?: string
    }
  | {
      type: 'session_expired'
      task_id: string
      session_version?: number
      code: string
    }

export interface CreateAgentTaskPayload {
  request_id: string
  message: string
  lang: 'zh' | 'en'
  session_version: number
  // Required for every conversational task; /clear may omit it.
  model_id?: string
  workspace_context?: WorkspaceFocusContext
}

export interface CreateAgentTaskResponse {
  task_id: string
  state: AgentTaskState
  session_version: number
}

export interface ClearAgentSessionResponse {
  cleared: boolean
  session_version: number
  cancelled_tasks: number
  deleted_events?: number
}

export interface CancelAgentTaskResponse {
  task_id: string
  state: AgentTaskState
  cancel_requested: boolean
  pending: boolean
  already_terminal: boolean
}

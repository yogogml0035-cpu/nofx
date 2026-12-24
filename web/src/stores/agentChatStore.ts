import { create } from 'zustand'
import type { AgentMessage } from '../types/agent'
import type { MessageActionProposal } from '../types/workspace'

interface AgentChatStoreState {
  activeUserId?: string
  messages: AgentMessage[]
  draftText: string
  loading: boolean
  hydrated: boolean
  setActiveUserId: (userId?: string) => void
  setMessages: (messages: AgentMessage[]) => void
  setDraftText: (draftText: string) => void
  updateMessages: (
    updater: (messages: AgentMessage[]) => AgentMessage[]
  ) => void
  updateProposalState: (
    proposalId: string,
    patch: Partial<MessageActionProposal>
  ) => void
  setLoading: (loading: boolean) => void
  setHydrated: (hydrated: boolean) => void
  resetForUser: (userId?: string, messages?: AgentMessage[]) => void
}

export const useAgentChatStore = create<AgentChatStoreState>((set) => ({
  activeUserId: undefined,
  messages: [],
  draftText: '',
  loading: false,
  hydrated: false,
  setActiveUserId: (userId) => set({ activeUserId: userId }),
  setMessages: (messages) => set({ messages }),
  setDraftText: (draftText) => set({ draftText }),
  updateMessages: (updater) =>
    set((state) => ({ messages: updater(state.messages) })),
  updateProposalState: (proposalId, patch) =>
    set((state) => ({
      messages: state.messages.map((message) => {
        if (!message.proposals || message.proposals.length === 0) {
          return message
        }
        let changed = false
        const nextProposals = message.proposals.map((proposal) => {
          if (proposal.proposal_id !== proposalId) return proposal
          changed = true
          return { ...proposal, ...patch }
        })
        return changed ? { ...message, proposals: nextProposals } : message
      }),
    })),
  setLoading: (loading) => set({ loading }),
  setHydrated: (hydrated) => set({ hydrated }),
  resetForUser: (userId, messages = []) =>
    set({
      activeUserId: userId,
      messages,
      draftText: '',
      loading: false,
      hydrated: true,
    }),
}))

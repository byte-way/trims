/**
 * Workspace store: the user's workspaces, the active one, its members,
 * invitations and usage.
 */

import { create } from 'zustand';
import { persist } from 'zustand/middleware';
import { apiFetch, type WorkspaceUsage as ApiWorkspaceUsage } from '@/lib/api';
import { 
  Workspace, 
  WorkspaceMember, 
  WorkspaceInvitation,
  UpdateWorkspaceData
} from '@/lib/types/workspace';

interface WorkspaceStore {
  // Current workspace state
  activeWorkspace: Workspace | null;
  workspaces: Workspace[];
  members: WorkspaceMember[];
  invitations: WorkspaceInvitation[];
  usageByWorkspace: Record<string, ApiWorkspaceUsage>;
  
  // Loading and error states
  isLoading: boolean;
  error: string | null;
  
  // Workspace management actions
  setActiveWorkspace: (workspace: Workspace | null) => void;
  addWorkspace: (workspace: Workspace) => void;
  updateWorkspace: (workspaceId: string, data: UpdateWorkspaceData) => void;
  deleteWorkspace: (workspaceId: string) => void;
  
  // Member management
  addMember: (member: WorkspaceMember) => void;
  removeMember: (memberId: string) => void;
  updateMemberRole: (memberId: string, role: WorkspaceMember['role']) => void;
  
  // Invitation management
  addInvitation: (invitation: WorkspaceInvitation) => void;
  acceptInvitation: (invitationId: string) => void;
  declineInvitation: (invitationId: string) => void;
  
  // Utility actions
  getWorkspaceById: (workspaceId: string) => Workspace | undefined;
  getWorkspaceBySlug: (slug: string) => Workspace | undefined;
  getCurrentMember: () => WorkspaceMember | undefined;
  getWorkspaceUsage: (workspaceId: string) => Promise<ApiWorkspaceUsage>;
  
  // Loading and error handling
  setLoading: (loading: boolean) => void;
  setError: (error: string | null) => void;
  clearError: () => void;
}

export const useWorkspaceStore = create<WorkspaceStore>()(
  persist(
    (set, get) => ({
      // Initial state - populated from API
      activeWorkspace: null,
      workspaces: [],
      members: [],
      invitations: [],
      usageByWorkspace: {},
      isLoading: false,
      error: null,

      // Workspace management actions
      setActiveWorkspace: (workspace) => {
        set({ activeWorkspace: workspace });
      },

      addWorkspace: (workspace) => {
        set((state) => ({
          workspaces: [...state.workspaces, workspace],
          activeWorkspace: workspace // Set new workspace as active
        }));
      },

      updateWorkspace: (workspaceId, data) => {
        set((state) => {
          const applyUpdate = (workspace: Workspace): Workspace => ({
            ...workspace,
            ...data,
            settings: data.settings ? { ...workspace.settings, ...data.settings } : workspace.settings,
            updatedAt: new Date()
          });

          const updatedWorkspaces = state.workspaces.map(workspace =>
            workspace.id === workspaceId
              ? applyUpdate(workspace)
              : workspace
          );

          const updatedActiveWorkspace = state.activeWorkspace?.id === workspaceId
            ? applyUpdate(state.activeWorkspace)
            : state.activeWorkspace;

          return {
            workspaces: updatedWorkspaces,
            activeWorkspace: updatedActiveWorkspace
          };
        });
      },

      deleteWorkspace: (workspaceId) => {
        set((state) => {
          const filteredWorkspaces = state.workspaces.filter(
            workspace => workspace.id !== workspaceId
          );

          // If deleting active workspace, set first available as active
          const newActiveWorkspace = state.activeWorkspace?.id === workspaceId
            ? filteredWorkspaces[0] || null
            : state.activeWorkspace;

          return {
            workspaces: filteredWorkspaces,
            activeWorkspace: newActiveWorkspace
          };
        });
      },

      // Member management
      addMember: (member) => {
        set((state) => ({
          members: [...state.members, member]
        }));
      },

      removeMember: (memberId) => {
        set((state) => ({
          members: state.members.filter(member => member.id !== memberId)
        }));
      },

      updateMemberRole: (memberId, role) => {
        set((state) => ({
          members: state.members.map(member =>
            member.id === memberId ? { ...member, role } : member
          )
        }));
      },

      // Invitation management
      addInvitation: (invitation) => {
        set((state) => ({
          invitations: [...state.invitations, invitation]
        }));
      },

      acceptInvitation: (invitationId) => {
        set((state) => ({
          invitations: state.invitations.map(invitation =>
            invitation.id === invitationId
              ? { ...invitation, status: 'accepted' as const }
              : invitation
          )
        }));
      },

      declineInvitation: (invitationId) => {
        set((state) => ({
          invitations: state.invitations.map(invitation =>
            invitation.id === invitationId
              ? { ...invitation, status: 'declined' as const }
              : invitation
          )
        }));
      },

      // Utility functions
      getWorkspaceById: (workspaceId) => {
        return get().workspaces.find(workspace => workspace.id === workspaceId);
      },

      getWorkspaceBySlug: (slug) => {
        return get().workspaces.find(workspace => workspace.slug === slug);
      },

      getCurrentMember: () => {
        const { activeWorkspace, members } = get();
        if (!activeWorkspace) return undefined;
        return members.find(member => member.workspaceId === activeWorkspace.id);
      },

      getWorkspaceUsage: async (workspaceId) => {
        const cached = get().usageByWorkspace[workspaceId];
        if (cached) {
          return cached;
        }

        const data = await apiFetch<ApiWorkspaceUsage>(`/api/workspaces/${workspaceId}/usage`);
        set((state) => ({
          usageByWorkspace: { ...state.usageByWorkspace, [workspaceId]: data }
        }));
        return data;
      },

      // Loading and error handling
      setLoading: (loading) => {
        set({ isLoading: loading });
      },

      setError: (error) => {
        set({ error });
      },

      clearError: () => {
        set({ error: null });
      }
    }),
    {
      name: 'workspace-store',
      partialize: (state) => ({
        activeWorkspaceId: state.activeWorkspace?.id
      })
    }
  )
);
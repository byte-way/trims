/**
 * Command palette store: the registered commands and their keyboard shortcuts.
 */

import { create } from 'zustand';
import { toast } from 'sonner';
import { useNewLinkStore } from './new-link-store';
import { useAppStore } from '@/lib/store';
import { Command, CommandGroup, CommandSearch, CommandExecutor } from '@/lib/types/command';

interface CommandStore {
  // State
  isOpen: boolean;
  searchQuery: string;
  selectedIndex: number;
  commandGroups: CommandGroup[];
  recentCommands: string[];
  isLoading: boolean;
  error: string | null;
  shortcutsOpen: boolean;

  // Actions
  setOpen: (open: boolean) => void;
  setSearchQuery: (query: string) => void;
  setSelectedIndex: (index: number) => void;
  setLoading: (loading: boolean) => void;
  setError: (error: string | null) => void;
  clearError: () => void;
  setShortcutsOpen: (open: boolean) => void;

  // Command management
  addCommandGroup: (group: CommandGroup) => void;
  removeCommandGroup: (groupId: string) => void;
  updateCommandGroup: (groupId: string, updates: Partial<CommandGroup>) => void;
  addCommand: (groupId: string, command: Command) => void;
  removeCommand: (groupId: string, commandId: string) => void;
  updateCommand: (groupId: string, commandId: string, updates: Partial<Command>) => void;

  // Command execution
  executeCommand: (commandId: string) => Promise<void>;
  executeSelectedCommand: () => Promise<void>;
  addToRecentCommands: (commandId: string) => void;

  // Navigation
  navigateUp: () => void;
  navigateDown: () => void;
  navigateNext: () => void;
  navigatePrevious: () => void;

  // Search
  getFilteredCommands: () => CommandGroup[];
  getAllCommands: () => Command[];
  getCommandById: (commandId: string) => Command | undefined;
}

/**
 * Default command groups.
 *
 * No `shortcut` labels here: these entries listed Cmd+1..5, Cmd+, and Cmd+E,
 * none of which is bound (the real shortcuts live in
 * components/layout/command-palette.tsx and are listed in
 * components/shared/keyboard-shortcuts-modal.tsx).
 */
const defaultCommandGroups: CommandGroup[] = [
  {
    id: 'navigation',
    title: 'Navigation',
    category: 'navigation',
    priority: 1,
    commands: [
      {
        id: 'nav-dashboard',
        title: 'Go to Dashboard',
        description: 'View your workspace overview',
        category: 'navigation',
        keywords: ['home', 'overview', 'main'],
        action: () => { window.location.href = '/dashboard' }
      },
      {
        id: 'nav-links',
        title: 'Go to Links',
        description: 'Manage your shortened links',
        category: 'navigation',
        keywords: ['urls', 'shorten', 'manage'],
        action: () => { window.location.href = '/links' }
      },
      {
        id: 'nav-analytics',
        title: 'Go to Analytics',
        description: 'View link performance and insights',
        category: 'navigation',
        keywords: ['stats', 'metrics', 'performance'],
        action: () => { window.location.href = '/analytics' }
      },
      {
        id: 'nav-campaigns',
        title: 'Go to Campaigns',
        description: 'Manage marketing campaigns',
        category: 'navigation',
        keywords: ['marketing', 'campaigns', 'promotions'],
        action: () => { window.location.href = '/campaigns' }
      },
      {
        id: 'nav-reports',
        title: 'Go to Reports',
        description: 'Generate and view reports',
        category: 'navigation',
        keywords: ['reports', 'export', 'data'],
        action: () => { window.location.href = '/reports' }
      }
    ]
  },
  {
    id: 'actions',
    title: 'Actions',
    category: 'actions',
    priority: 2,
    commands: [
      {
        id: 'action-new-link',
        title: 'Create New Link',
        description: 'Shorten a new URL',
        category: 'actions',
        keywords: ['create', 'add', 'url', 'shorten'],
        action: () => {
          useNewLinkStore.getState().open();
        }
      },
      {
        id: 'action-new-campaign',
        title: 'Create New Campaign',
        description: 'Start a new marketing campaign',
        category: 'actions',
        keywords: ['campaign', 'marketing', 'create'],
        action: () => {
          window.location.href = '/campaigns';
        }
      },
      {
        id: 'action-export-data',
        title: 'Export Analytics Data',
        description: 'Download your analytics data',
        category: 'actions',
        keywords: ['export', 'download', 'csv', 'data'],
        action: async () => {
          try {
            const { activeWorkspace } = useAppStore.getState();
            const workspaceId = activeWorkspace?.id ?? '';
            const res = await fetch(`/api/analytics-export?workspace=${workspaceId}&format=csv`, { credentials: 'include' });
            if (!res.ok) {
              // Plan-gated for free/lower tiers: open the upgrade modal.
              if (res.status === 403) {
                const body = await res.json().catch(() => null);
                if (body && body.code === 'upgrade_required') {
                  const { triggerUpgrade } = await import('@/lib/store/upgrade-store');
                  triggerUpgrade({ feature: body.feature, requiredPlan: body.requiredPlan, message: body.error });
                  return;
                }
              }
              throw new Error('Export failed');
            }
            const blob = await res.blob();
            const url = window.URL.createObjectURL(blob);
            const a = document.createElement('a');
            a.href = url;
            a.download = `trims-links-${new Date().toISOString().split('T')[0]}.csv`;
            a.click();
            window.URL.revokeObjectURL(url);
            toast.success('Analytics export downloaded');
          } catch {
            toast.error('Failed to export analytics');
          }
        }
      }
    ]
  },
  {
    id: 'workspace',
    title: 'Workspace',
    category: 'workspace',
    priority: 3,
    commands: [
      {
        id: 'workspace-settings',
        title: 'Workspace Settings',
        description: 'Configure workspace preferences',
        category: 'workspace',
        keywords: ['settings', 'preferences', 'config'],
        action: () => {
          window.location.href = '/settings/workspace';
        }
      },
      {
        id: 'workspace-members',
        title: 'Manage Team Members',
        description: 'Add or remove team members',
        category: 'workspace',
        keywords: ['team', 'members', 'users', 'invite'],
        action: () => {
          window.location.href = '/team';
        }
      },
      {
        id: 'workspace-billing',
        title: 'Billing & Usage',
        description: 'View billing information and usage',
        category: 'workspace',
        keywords: ['billing', 'usage', 'subscription', 'plan'],
        action: () => {
          window.location.href = '/billing';
        }
      }
    ]
  },
  {
    id: 'settings',
    title: 'Settings',
    category: 'settings',
    priority: 4,
    commands: [
      {
        id: 'settings-profile',
        title: 'Profile Settings',
        description: 'Update your profile information',
        category: 'settings',
        keywords: ['profile', 'account', 'personal'],
        action: () => {
          window.location.href = '/settings';
        }
      },
      {
        id: 'settings-api',
        title: 'API Keys',
        description: 'Manage your API keys',
        category: 'settings',
        keywords: ['api', 'keys', 'tokens', 'developer'],
        action: () => {
          window.location.href = '/api-tokens';
        }
      },
      {
        id: 'settings-integrations',
        title: 'Integrations (coming soon)',
        description: 'Preview the planned integration catalogue',
        category: 'settings',
        keywords: ['integrations', 'webhooks', 'connections'],
        action: () => {
          window.location.href = '/integrations';
        }
      }
    ]
  },
  {
    id: 'help',
    title: 'Help & Support',
    category: 'help',
    priority: 5,
    commands: [
      {
        id: 'help-docs',
        title: 'Documentation',
        description: 'View help documentation',
        category: 'help',
        keywords: ['docs', 'documentation', 'help', 'guide'],
        action: () => {
          // Our own docs page, not the old trims.io host; noopener so a
          // new tab can't reach back into this one.
          window.open('/docs', '_blank', 'noopener,noreferrer');
        }
      },
      {
        id: 'help-support',
        title: 'Contact Support',
        description: 'Get help from our support team',
        category: 'help',
        keywords: ['support', 'contact', 'help', 'ticket'],
        action: () => {
          window.location.href = '/help';
        }
      },
      {
        id: 'help-keyboard',
        title: 'Keyboard Shortcuts',
        description: 'View all keyboard shortcuts',
        category: 'help',
        keywords: ['shortcuts', 'keyboard', 'hotkeys'],
        action: () => {
          useCommandStore.getState().setShortcutsOpen(true);
        }
      }
    ]
  }
];

/**
 * Advanced command palette store
 */
export const useCommandStore = create<CommandStore>((set, get) => ({
  // Initial state
  isOpen: false,
  searchQuery: '',
  selectedIndex: 0,
  commandGroups: defaultCommandGroups,
  recentCommands: [],
  isLoading: false,
  error: null,
  shortcutsOpen: false,

  // Basic actions
  setOpen: (open) => {
    set({ isOpen: open });
    if (open) {
      set({ selectedIndex: 0, searchQuery: '' });
    }
  },

  setSearchQuery: (query) => {
    set({ searchQuery: query, selectedIndex: 0 });
  },

  setSelectedIndex: (index) => {
    set({ selectedIndex: index });
  },

  setLoading: (loading) => {
    set({ isLoading: loading });
  },

  setError: (error) => {
    set({ error });
  },

  clearError: () => {
    set({ error: null });
  },

  setShortcutsOpen: (open) => {
    set({ shortcutsOpen: open });
  },

  // Command management
  addCommandGroup: (group) => {
    set((state) => ({
      commandGroups: [...state.commandGroups, { ...group, priority: group.priority || 999 }]
        .sort((a, b) => a.priority - b.priority)
    }));
  },

  removeCommandGroup: (groupId) => {
    set((state) => ({
      commandGroups: state.commandGroups.filter(group => group.id !== groupId)
    }));
  },

  updateCommandGroup: (groupId, updates) => {
    set((state) => ({
      commandGroups: state.commandGroups.map(group =>
        group.id === groupId ? { ...group, ...updates } : group
      )
    }));
  },

  addCommand: (groupId, command) => {
    set((state) => ({
      commandGroups: state.commandGroups.map(group =>
        group.id === groupId
          ? { ...group, commands: [...group.commands, command] }
          : group
      )
    }));
  },

  removeCommand: (groupId, commandId) => {
    set((state) => ({
      commandGroups: state.commandGroups.map(group =>
        group.id === groupId
          ? { ...group, commands: group.commands.filter(cmd => cmd.id !== commandId) }
          : group
      )
    }));
  },

  updateCommand: (groupId, commandId, updates) => {
    set((state) => ({
      commandGroups: state.commandGroups.map(group =>
        group.id === groupId
          ? {
              ...group,
              commands: group.commands.map(command =>
                command.id === commandId ? { ...command, ...updates } : command
              )
            }
          : group
      )
    }));
  },

  // Command execution
  executeCommand: async (commandId) => {
    const command = get().getCommandById(commandId);
    if (!command) {
      set({ error: 'Command not found' });
      return;
    }

    set({ isLoading: true, error: null });

    try {
      await CommandExecutor.executeCommand(command);
      get().addToRecentCommands(commandId);
      get().setOpen(false);
    } catch (error) {
      const errorMessage = error instanceof Error ? error.message : 'Command execution failed';
      set({ error: errorMessage });
    } finally {
      set({ isLoading: false });
    }
  },

  executeSelectedCommand: async () => {
    const filteredCommands = get().getFilteredCommands();
    const allCommands = filteredCommands.flatMap(group => group.commands);
    const selectedCommand = allCommands[get().selectedIndex];
    
    if (selectedCommand) {
      await get().executeCommand(selectedCommand.id);
    }
  },

  addToRecentCommands: (commandId) => {
    set((state) => {
      const recentCommands = [commandId, ...state.recentCommands.filter(id => id !== commandId)];
      return {
        recentCommands: recentCommands.slice(0, 10) // Keep only 10 recent commands
      };
    });
  },

  // Navigation
  navigateUp: () => {
    const filteredCommands = get().getFilteredCommands();
    const totalCommands = filteredCommands.reduce((sum, group) => sum + group.commands.length, 0);
    
    if (totalCommands === 0) return;
    
    set((state) => ({
      selectedIndex: state.selectedIndex > 0 ? state.selectedIndex - 1 : totalCommands - 1
    }));
  },

  navigateDown: () => {
    const filteredCommands = get().getFilteredCommands();
    const totalCommands = filteredCommands.reduce((sum, group) => sum + group.commands.length, 0);
    
    if (totalCommands === 0) return;
    
    set((state) => ({
      selectedIndex: state.selectedIndex < totalCommands - 1 ? state.selectedIndex + 1 : 0
    }));
  },

  navigateNext: () => {
    get().navigateDown();
  },

  navigatePrevious: () => {
    get().navigateUp();
  },

  // Search and filtering
  getFilteredCommands: () => {
    const { commandGroups, searchQuery, recentCommands } = get();
    return CommandSearch.searchCommands(commandGroups, searchQuery, recentCommands);
  },

  getAllCommands: () => {
    return get().commandGroups.flatMap(group => group.commands);
  },

  getCommandById: (commandId) => {
    return get().getAllCommands().find(cmd => cmd.id === commandId);
  }
}));
// Import React for the hook
import * as React from 'react';

/**
 * Workspace types.
 */

export interface Workspace {
  id: string;
  name: string;
  slug: string;
  plan: WorkspacePlan;
  logo?: string;
  description?: string;
  createdAt: Date;
  updatedAt: Date;
  settings: WorkspaceSettings;
  limits: WorkspaceLimits;
  billing: WorkspaceBilling;
  /**
   * Caller's effective role in this workspace, returned by /api/workspaces.
   * Used by the frontend to gate role-guarded UI actions (invite / change role
   * / remove) without a second round-trip. The backend enforces the same rules
   * this is defense-in-depth only.
   */
  role?: WorkspaceRole | 'client';
  // Branding / white-label: populated by /api/workspaces. All optional so
  // free-plan workspaces omit them cleanly.
  brand_color?: string;
  favicon_url?: string;
  custom_dashboard_domain?: string;
  white_label?: boolean;
}

type WorkspacePlan = 
  | 'free'
  | 'starter' 
  | 'pro'
  | 'enterprise'
  | 'custom';

interface WorkspaceSettings {
  timezone: string;
  dateFormat: 'MM/DD/YYYY' | 'DD/MM/YYYY' | 'YYYY-MM-DD';
  timeFormat: '12h' | '24h';
  currency: string;
  language: string;
  theme: 'light' | 'dark' | 'system';
  notifications: NotificationSettings;
}

interface NotificationSettings {
  email: boolean;
  slack: boolean;
  webhook: boolean;
  frequency: 'realtime' | 'daily' | 'weekly' | 'monthly';
}

interface WorkspaceLimits {
  links: number;
  clicks: number;
  workspaces: number;
  teamMembers: number;
  apiCalls: number;
  storage: number; // in MB
}

interface WorkspaceBilling {
  subscriptionId?: string;
  customerId?: string;
  currentPeriodStart: Date;
  currentPeriodEnd: Date;
  status: 'active' | 'canceled' | 'past_due' | 'unpaid';
  trialEnd?: Date;
  nextInvoice?: Date;
}

export interface WorkspaceMember {
  id: string;
  workspaceId: string;
  userId: string;
  role: WorkspaceRole;
  permissions: Permission[];
  joinedAt: Date;
  invitedBy?: string;
}

type WorkspaceRole = 
  | 'owner'
  | 'admin' 
  | 'editor'
  | 'viewer'
  | 'billing';

interface Permission {
  resource: string;
  actions: ('create' | 'read' | 'update' | 'delete')[];
}

export interface WorkspaceInvitation {
  id: string;
  workspaceId: string;
  email: string;
  role: WorkspaceRole;
  invitedBy: string;
  invitedAt: Date;
  expiresAt: Date;
  status: 'pending' | 'accepted' | 'declined' | 'expired';
}

export interface UpdateWorkspaceData {
  name?: string;
  slug?: string;
  description?: string;
  logo?: string;
  settings?: Partial<WorkspaceSettings>;
}
/**
 * Command palette types.
 */

export interface Command {
  id: string;
  title: string;
  description?: string;
  category: CommandCategory;
  icon?: React.ComponentType<{ className?: string }>;
  shortcut?: string[];
  keywords?: string[];
  action: () => void | Promise<void>;
  disabled?: boolean;
  disabledReason?: string;
  badge?: {
    text: string;
    variant: 'default' | 'secondary' | 'destructive' | 'outline';
  };
}

type CommandCategory = 
  | 'navigation'
  | 'actions'
  | 'workspace'
  | 'analytics'
  | 'settings'
  | 'help'
  | 'recent';

export interface CommandGroup {
  id: string;
  title: string;
  category: CommandCategory;
  commands: Command[];
  priority: number;
}

export interface CommandPaletteConfig {
  maxRecentCommands: number;
  debounceMs: number;
  showCategories: boolean;
  showShortcuts: boolean;
  fuzzySearch: boolean;
  caseSensitive: boolean;
}

/**
 * Command search and filtering utilities
 */
export class CommandSearch {
  static searchCommands(
    commandGroups: CommandGroup[], 
    query: string, 
    recentCommands: string[],
    config: Partial<CommandPaletteConfig> = {}
  ): CommandGroup[] {
    const {
      fuzzySearch = true,
      caseSensitive = false,
      maxRecentCommands = 5
    } = config;

    if (!query.trim()) {
      return this.getDefaultCommandGroups(commandGroups, recentCommands, maxRecentCommands);
    }

    const searchTerms = this.tokenizeQuery(query, caseSensitive);
    const filteredGroups: CommandGroup[] = [];

    for (const group of commandGroups) {
      const filteredCommands = group.commands.filter(command => 
        this.matchesCommand(command, searchTerms, fuzzySearch, caseSensitive)
      );

      if (filteredCommands.length > 0) {
        filteredGroups.push({
          ...group,
          commands: this.sortCommandsByRelevance(filteredCommands, searchTerms, recentCommands)
        });
      }
    }

    return this.sortGroupsByRelevance(filteredGroups, query);
  }

  private static tokenizeQuery(query: string, caseSensitive: boolean): string[] {
    const processedQuery = caseSensitive ? query : query.toLowerCase();
    return processedQuery
      .split(/\s+/)
      .filter(term => term.length > 0)
      .map(term => term.replace(/[^a-z0-9]/gi, ''))
      .filter(term => term.length > 0);
  }

  private static matchesCommand(
    command: Command, 
    searchTerms: string[], 
    fuzzySearch: boolean,
    caseSensitive: boolean
  ): boolean {
    if (command.disabled) return false;

    const searchText = this.getCommandSearchText(command, caseSensitive);
    
    if (fuzzySearch) {
      return searchTerms.every(term => 
        this.fuzzyMatch(searchText, term)
      );
    } else {
      return searchTerms.every(term => 
        searchText.includes(term)
      );
    }
  }

  private static getCommandSearchText(command: Command, caseSensitive: boolean): string {
    const text = [
      command.title,
      command.description,
      command.category,
      ...(command.keywords || [])
    ].filter(Boolean).join(' ');

    return caseSensitive ? text : text.toLowerCase();
  }

  private static fuzzyMatch(text: string, pattern: string): boolean {
    const patternLength = pattern.length;
    const textLength = text.length;
    
    if (patternLength > textLength) return false;
    
    let patternIndex = 0;
    let textIndex = 0;
    
    while (patternIndex < patternLength && textIndex < textLength) {
      if (pattern[patternIndex] === text[textIndex]) {
        patternIndex++;
      }
      textIndex++;
    }
    
    return patternIndex === patternLength;
  }

  private static getDefaultCommandGroups(
    commandGroups: CommandGroup[], 
    recentCommands: string[], 
    maxRecentCommands: number
  ): CommandGroup[] {
    // Add recent commands group if there are any
    if (recentCommands.length > 0) {
      const recentCommandsGroup: CommandGroup = {
        id: 'recent',
        title: 'Recent',
        category: 'recent',
        priority: 0,
        commands: []
      };

      // Get recent commands from all groups
      const allCommands = commandGroups.flatMap(group => group.commands);
      const recentCommandObjects = recentCommands
        .slice(0, maxRecentCommands)
        .map(commandId => allCommands.find(cmd => cmd.id === commandId))
        .filter(Boolean) as Command[];

      if (recentCommandObjects.length > 0) {
        recentCommandsGroup.commands = recentCommandObjects;
        return [recentCommandsGroup, ...commandGroups];
      }
    }

    return commandGroups;
  }

  private static sortCommandsByRelevance(
    commands: Command[], 
    searchTerms: string[], 
    recentCommands: string[]
  ): Command[] {
    return commands.sort((a, b) => {
      // Recent commands first
      const aRecent = recentCommands.includes(a.id);
      const bRecent = recentCommands.includes(b.id);
      if (aRecent && !bRecent) return -1;
      if (!aRecent && bRecent) return 1;

      // Then by title match quality
      const aScore = this.calculateRelevanceScore(a, searchTerms);
      const bScore = this.calculateRelevanceScore(b, searchTerms);
      return bScore - aScore;
    });
  }

  private static calculateRelevanceScore(command: Command, searchTerms: string[]): number {
    let score = 0;
    const title = command.title.toLowerCase();
    const description = (command.description || '').toLowerCase();
    const keywords = (command.keywords || []).map(k => k.toLowerCase());

    for (const term of searchTerms) {
      // Exact title match
      if (title === term) score += 100;
      // Title starts with term
      else if (title.startsWith(term)) score += 80;
      // Title contains term
      else if (title.includes(term)) score += 60;
      // Keywords match
      else if (keywords.some(keyword => keyword.includes(term))) score += 40;
      // Description contains term
      else if (description.includes(term)) score += 20;
    }

    return score;
  }

  private static sortGroupsByRelevance(groups: CommandGroup[], query: string): CommandGroup[] {
    return groups.sort((a, b) => {
      // Recent commands group always first
      if (a.category === 'recent') return -1;
      if (b.category === 'recent') return 1;

      // Then by priority
      if (a.priority !== b.priority) return a.priority - b.priority;

      // Then by number of matching commands
      return b.commands.length - a.commands.length;
    });
  }
}

/**
 * Command execution utilities with error handling
 */
export class CommandExecutor {
  static async executeCommand(
    command: Command, 
    onSuccess?: () => void,
    onError?: (error: Error) => void
  ): Promise<void> {
    try {
      if (command.disabled) {
        throw new Error(command.disabledReason || 'Command is disabled');
      }

      const result = command.action();
      
      if (result instanceof Promise) {
        await result;
      }

      onSuccess?.();
    } catch (error) {
      const commandError = error instanceof Error ? error : new Error('Command execution failed');
      onError?.(commandError);
      throw commandError;
    }
  }

  static validateKeyboardEvent(event: KeyboardEvent, shortcut: string[]): boolean {
    const pressedKeys: string[] = [];

    if (event.metaKey) pressedKeys.push('cmd');
    if (event.ctrlKey) pressedKeys.push('ctrl');
    if (event.altKey) pressedKeys.push('alt');
    if (event.shiftKey) pressedKeys.push('shift');

    // Add the actual key pressed
    if (event.key) {
      const key = event.key.toLowerCase();
      if (!['meta', 'control', 'alt', 'shift'].includes(key)) {
        pressedKeys.push(key);
      }
    }

    // Check if all shortcut keys are pressed
    return shortcut.every(key => 
      pressedKeys.includes(key.toLowerCase())
    );
  }
}
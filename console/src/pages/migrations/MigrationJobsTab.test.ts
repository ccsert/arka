import { describe, expect, it } from 'vitest';
import { classifyMigrationFailure } from './MigrationJobsTab';

describe('migration failure phase', () => {
  it('does not present post-import index errors as failed file writes', () => {
    expect(classifyMigrationFailure({ status: 'failed', failedCount: 0, lastError: 'reindex target repository: invalid_input: invalid npm version' })).toBe('index');
  });
  it('separates item errors, generic task failures and successful receipts', () => {
    expect(classifyMigrationFailure({ status: 'failed', failedCount: 14 })).toBe('items');
    expect(classifyMigrationFailure({ status: 'failed', failedCount: 14, lastError: 'reindex target repository: invalid_input: invalid npm version' })).toBe('items-and-index');
    expect(classifyMigrationFailure({ status: 'failed', failedCount: 0 })).toBe('task');
    expect(classifyMigrationFailure({ status: 'completed', failedCount: 0 })).toBeNull();
  });
});

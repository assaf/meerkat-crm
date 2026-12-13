import { apiJson } from './client';

export interface LinkedinSyncResult {
  synced: number;
  not_found: number;
  no_entries: number;
  fetch_failed: number;
  processed: number;
  remaining: number;
  cost: number;
}

// Triggers a bounded sync of newly added contacts (never yet synced) from
// LinkedIn via HarvestAPI. Runs synchronously server-side within a short
// budget (LINKEDIN_SYNC_DAILY_LIMIT contacts, 45s); leftovers stay queued
// for the next run (button or daily job).
export async function syncNewContactsFromLinkedin(): Promise<LinkedinSyncResult> {
  return apiJson<LinkedinSyncResult>('/linkedin/sync', { method: 'POST' });
}

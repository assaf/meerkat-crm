-- linkedin_synced_at marks contacts already attempted by the HarvestAPI
-- LinkedIn sync (backend/linkedin), so scheduled runs only process new
-- contacts. NULL = never attempted.
ALTER TABLE contacts ADD COLUMN linkedin_synced_at TIMESTAMPTZ;

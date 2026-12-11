-- Completing a recurring reminder with reoccur_from_completion = false used to mark it completed
-- for good (9c7e93f, shipped from v0.6.0 to v1.7.0). Nothing else leaves a recurring reminder
-- completed, so every such row is one of those. They come back at the first occurrence after
-- today on their original schedule: an overdue date would send a mail for each at once.
-- Skipped: rows of deleted users, deleted or deceased contacts, rows the user has already replaced
-- with an active reminder, all but the newest of identical ended rows, and dates too old for the
-- step limit below, which would otherwise leave no next date and fail the migration.
UPDATE reminders
SET completed = false,
    email_sent = false,
    updated_at = NOW(),
    remind_at = (
        WITH RECURSIVE steps(i) AS (
            SELECT 1 UNION ALL SELECT i + 1 FROM steps WHERE i < 5200
        )
        SELECT next_at
        FROM (
            SELECT i, CASE reminders.recurrence
                WHEN 'weekly' THEN reminders.remind_at + (i * 7) * INTERVAL '1 day'
                WHEN 'monthly' THEN date_trunc('month', reminders.remind_at + i * INTERVAL '1 month')
                WHEN 'quarterly' THEN date_trunc('month', reminders.remind_at + (i * 3) * INTERVAL '1 month')
                WHEN 'six-months' THEN date_trunc('month', reminders.remind_at + (i * 6) * INTERVAL '1 month')
                WHEN 'yearly' THEN date_trunc('month', reminders.remind_at + (i * 12) * INTERVAL '1 month')
            END AS next_at
            FROM steps
        )
        WHERE next_at::date > CURRENT_DATE
        ORDER BY i
        LIMIT 1
    )
WHERE completed = true
  AND deleted_at IS NULL
  AND recurrence IN ('weekly', 'monthly', 'quarterly', 'six-months', 'yearly')
  AND remind_at::date > CURRENT_DATE - INTERVAL '90 years'
  AND contact_id IN (SELECT id FROM contacts WHERE deleted_at IS NULL AND is_deceased = false)
  AND user_id IN (SELECT id FROM users WHERE deleted_at IS NULL)
  AND NOT EXISTS (
      SELECT 1 FROM reminders AS other
      WHERE other.deleted_at IS NULL
        AND other.id <> reminders.id
        AND other.user_id = reminders.user_id
        AND other.contact_id = reminders.contact_id
        AND other.recurrence = reminders.recurrence
        AND (
            -- An active reminder with the same message, or the same yearly date (a birthday
            -- reminder is matched by date, and its message depends on the language).
            (other.completed = false AND (
                other.message = reminders.message
                OR (reminders.recurrence = 'yearly'
                    AND to_char(other.remind_at, 'MM-DD') = to_char(reminders.remind_at, 'MM-DD'))
            ))
            OR (other.completed = true AND other.message = reminders.message AND other.id > reminders.id)
        )
  );

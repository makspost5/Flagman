-- Who may sign in (FLAGMAN_HUB_ALLOWED_EMAILS, FLAGMAN_HUB_ALLOWED_DOMAINS).
--
-- facts is what the person's last sign-in said that decides their role and whether they may
-- sign in, as JSON: {"email": "...", "names": [...], "groups": [...]}. email is there only when
-- the identity provider verified it; names are compared with FLAGMAN_HUB_ADMINS, groups with
-- FLAGMAN_HUB_ADMIN_GROUPS. When the list is on, the hub decides again from it at every start,
-- for the settings of that start, and ends the sign-ins of people the list keeps out.
-- NULL for the emergency admin and for people who have not signed in since this migration.
ALTER TABLE users ADD COLUMN facts TEXT;

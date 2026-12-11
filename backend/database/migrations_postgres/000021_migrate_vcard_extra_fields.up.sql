-- vCard properties URL, IMPP, TITLE, ROLE and ANNIVERSARY used to be unmapped and
-- were therefore stored in the hidden vcard_extra blob. They are now first-class
-- columns. Move any existing values out of vcard_extra into the new columns and
-- strip them from vcard_extra so they are not emitted twice on the next export.
--
-- Only rows whose vcard_extra holds valid, non-empty JSON are touched. Columns are
-- only filled when still empty, so this never clobbers values set after the upgrade.
-- Item-grouped variants (e.g. "item1.URL") and other X-* properties are left in
-- vcard_extra untouched, preserving round-trip fidelity.

-- TITLE -> job_title
UPDATE contacts
SET job_title = (CASE WHEN vcard_extra IS JSON THEN vcard_extra::jsonb #>> '{properties,TITLE,0,Value}' END)
WHERE job_title = ''
  AND vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN vcard_extra::jsonb #>> '{properties,TITLE,0,Value}' END) IS NOT NULL;

-- ROLE -> role
UPDATE contacts
SET role = (CASE WHEN vcard_extra IS JSON THEN vcard_extra::jsonb #>> '{properties,ROLE,0,Value}' END)
WHERE role = ''
  AND vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN vcard_extra::jsonb #>> '{properties,ROLE,0,Value}' END) IS NOT NULL;

-- ANNIVERSARY -> anniversary
UPDATE contacts
SET anniversary = (CASE WHEN vcard_extra IS JSON THEN vcard_extra::jsonb #>> '{properties,ANNIVERSARY,0,Value}' END)
WHERE anniversary = ''
  AND vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN vcard_extra::jsonb #>> '{properties,ANNIVERSARY,0,Value}' END) IS NOT NULL;

-- URL -> urls (array of {type,value}); the original TYPE is not preserved, default to "home"
UPDATE contacts
SET urls = (
  SELECT COALESCE(jsonb_agg(jsonb_build_object('type', 'home', 'value', elem->>'Value') ORDER BY ord)::text, '[]')
  FROM jsonb_array_elements(vcard_extra::jsonb #> '{properties,URL}') WITH ORDINALITY AS t(elem, ord)
  WHERE elem->>'Value' IS NOT NULL AND elem->>'Value' != ''
)
WHERE urls = '[]'
  AND vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,URL}') END) = 'array';

-- IMPP -> impps (service taken from the X-SERVICE-TYPE parameter when present)
UPDATE contacts
SET impps = (
  SELECT COALESCE(jsonb_agg(jsonb_build_object('type', COALESCE(elem #>> '{Params,X-SERVICE-TYPE,0}', ''), 'value', elem->>'Value') ORDER BY ord)::text, '[]')
  FROM jsonb_array_elements(vcard_extra::jsonb #> '{properties,IMPP}') WITH ORDINALITY AS t(elem, ord)
  WHERE elem->>'Value' IS NOT NULL AND elem->>'Value' != ''
)
WHERE impps = '[]'
  AND vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,IMPP}') END) = 'array';

-- Strip the migrated properties from vcard_extra to prevent double emission on export
UPDATE contacts
SET vcard_extra = ((vcard_extra::jsonb #- '{properties,URL}' #- '{properties,IMPP}' #- '{properties,TITLE}' #- '{properties,ROLE}' #- '{properties,ANNIVERSARY}'))::text
WHERE vcard_extra IS NOT NULL AND vcard_extra != '' AND vcard_extra IS JSON
  AND (
    (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,URL}') END) IS NOT NULL OR
    (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,IMPP}') END) IS NOT NULL OR
    (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,TITLE}') END) IS NOT NULL OR
    (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,ROLE}') END) IS NOT NULL OR
    (CASE WHEN vcard_extra IS JSON THEN jsonb_typeof(vcard_extra::jsonb #> '{properties,ANNIVERSARY}') END) IS NOT NULL
  );

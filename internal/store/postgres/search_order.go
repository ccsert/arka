package postgres

// The presentation sort is opt-in. Parse only version-shaped coordinates;
// floating labels (such as latest), hashes and files without versions use
// the update timestamp. Accept shorter and four-number package versions
// without treating arbitrary account or asset names as versions.
const searchVersionSource = `
 FROM hits h
 JOIN assets a ON a.id=h.id
 LEFT JOIN artifacts c ON c.id=a.artifact_id AND c.repo_id=a.repo_id
` + packageVersionLateral

const packageVersionLateral = `
 CROSS JOIN LATERAL (
   SELECT regexp_match(
     CASE WHEN length(c.version)<=256 THEN c.version ELSE NULL END,
     $version$^[vV]?(0|[1-9][0-9]*)(?:\.(0|[1-9][0-9]*))?(?:\.(0|[1-9][0-9]*))?(?:\.(0|[1-9][0-9]*))?(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$$version$
   ) AS parts
 ) version
`

// PostgreSQL sorts arrays element-wise. The precursor encoding places
// numeric identifiers before text, and numeric values by digit length,
// without risking overflow or lexically ordering rc.10 before rc.2.
const packageVersionOrder = `
 (version.parts IS NOT NULL) DESC,
 COALESCE(version.parts[1]::numeric,0) DESC,
 COALESCE(version.parts[2]::numeric,0) DESC,
 COALESCE(version.parts[3]::numeric,0) DESC,
 COALESCE(version.parts[4]::numeric,0) DESC,
 (version.parts[5] IS NULL) DESC,
 ARRAY(
   SELECT CASE
     WHEN prerelease.part ~ '^[0-9]+$' THEN
       '0' || lpad(length(ltrim(prerelease.part,'0'))::text,4,'0') || ltrim(prerelease.part,'0')
     ELSE '1' || prerelease.part
   END
   FROM unnest(string_to_array(version.parts[5],'.')) WITH ORDINALITY AS prerelease(part,pos)
   ORDER BY prerelease.pos
 ) COLLATE "C" DESC
`

const searchVersionOrder = packageVersionOrder + ",a.updated_at DESC,h.repo_name,h.path,h.id"

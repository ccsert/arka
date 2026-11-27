-- scenario search_empty
{{search}} ORDER BY r.name,a.path;

-- scenario search_rare
{{search}} AND {{substring_rare}} ORDER BY r.name,a.path;

-- scenario search_common
{{search}} AND {{substring_common}} ORDER BY r.name,a.path;

-- scenario search_sha256
{{search}} AND a.sha256={{digest}} ORDER BY r.name,a.path;

-- scenario search_one_repo
{{search_one}} ORDER BY r.name,a.path;

"""Render the fixed SQL controls with deterministic constants from the snapshot."""
import hashlib
import re
from fixture import HERE, psql

SEARCH = """SELECT a.id,a.repo_id,a.path,a.content_type,a.size_bytes,a.sha256,a.sha1,a.md5,
    a.created_at,a.updated_at,a.sha512,a.uploader,a.uploader_ip,a.origin,a.download_count,a.last_downloaded_at,
    coalesce(c.namespace,''),coalesce(c.name,''),coalesce(c.version,'')
FROM assets a JOIN repositories r ON r.id=a.repo_id
LEFT JOIN artifacts c ON c.id=a.artifact_id AND c.repo_id=a.repo_id
WHERE r.online AND a.repo_id=ANY({}::uuid[])"""


def sql_controls():
    # quote_literal on the server; no cursor-finding OFFSET is timed in the keyset query.
    hot = "md5('r0')::uuid"
    repos = psql("SELECT quote_literal(array_agg(id ORDER BY name)::text) FROM repositories WHERE online")
    path = psql(f"SELECT quote_literal(path) FROM assets WHERE repo_id={hot} ORDER BY path OFFSET 199999 LIMIT 1")
    audit_time, audit_id = psql("""SELECT quote_literal(created_at),quote_literal(id)
        FROM audit_events ORDER BY created_at DESC,id DESC OFFSET 9999 LIMIT 1""").split("|")
    audit_fields = ["actor", "action", "resource_type", "resource_id", "request_id"]

    def substring(term):
        fields = ["a.path", "r.name", "c.namespace", "c.name", "c.version"]
        return "(" + " OR ".join(f"strpos(lower({f}),'{term}')>0" for f in fields) + ")"

    cold = "'{" + psql("SELECT id FROM repositories WHERE name='perf-r0001'") + "}'"
    values = dict(hot=hot, search=SEARCH.format(repos), search_one=SEARCH.format(cold),
                  substring_rare=substring("rare-key"), substring_common=substring("packages"),
                  digest="'" + hashlib.sha256(b"0").hexdigest() + "'", asset_cursor=path,
                  audit_time=audit_time+"::timestamptz", audit_id=audit_id+"::uuid",
                  audit_columns="id,actor,action,resource_type,resource_id,outcome,detail,request_id,created_at",
                  audit_keyword="(" + " OR ".join(f"{f} ILIKE '%rare.audit%'" for f in audit_fields) + ")")
    controls = {}
    for file in sorted((HERE / "queries").glob("*.sql")):
        sections = re.split(r"^-- scenario ([a-z0-9_]+)\s*$", file.read_text(), flags=re.M)
        for name, query in zip(sections[1::2], sections[2::2]):
            if name in controls:
                raise ValueError("duplicate scenario: " + name)
            controls[name] = re.sub(r"{{(\w+)}}", lambda m: values[m[1]], query.strip())
    for left, right in [("assets_deep_offset", "assets_deep_keyset"), ("audit_deep_offset", "audit_deep_keyset"),
                        ("quota_hot_sum", "quota_hot_delta_model"), ("repo_stats_per_repo", "repo_stats_grouped")]:
        # Include result order when comparing the page, not just set membership.
        if psql(controls[left]) != psql(controls[right]):
            raise ValueError("different rows for " + left + " and " + right)
    return controls

"""Provision just the local disposable database and check its deterministic inputs."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
from urllib.parse import quote

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent.parent
DB = "arka_perf_bench"
CONTAINER = "arka-postgres-1"
BASE = "01abb510bb29d3143df9013881321600374da22f"


def run(args, **kwargs):
    return subprocess.run(args, check=True, text=True, **kwargs)


def read(args, **kwargs):
    return run(args, stdout=subprocess.PIPE, **kwargs).stdout.strip()


def container(*args):
    return ["docker", "exec", "-i", CONTAINER, *args]


def psql(sql, db=DB):
    return read(container("psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-U", "arka", "-d", db), input=sql)


def fixture_hash(overlay):
    files = ["seed_1m.sql", "group_rbac.sql"] if overlay else ["seed_1m.sql"]
    return hashlib.sha256(b"".join((HERE / name).read_bytes() for name in files)).hexdigest()


def go_env():
    mapping = read(["docker", "port", CONTAINER, "5432/tcp"]).splitlines()
    if not any(line in ("127.0.0.1:5439", "0.0.0.0:5439") for line in mapping):
        raise ValueError("local Compose mapping 127.0.0.1:5439 is required")
    password = quote(os.getenv("ARKA_PERF_PG_PASSWORD", "arka-dev-password"), safe="")
    env = {k: v for k, v in os.environ.items() if not k.startswith(("PG", "ARKA_"))}
    env["ARKA_DATABASE_URL"] = f"postgres://arka:{password}@127.0.0.1:5439/{DB}?sslmode=disable&pool_max_conns=8"
    return env


def migrate(cwd, env):
    run(["go", "run", "./cmd/arka", "migrate"], cwd=cwd, env=env)


def baseline_migrate(env):
    # On a fresh candidate, backfill its migrations *after* loading the exact baseline schema.
    with tempfile.TemporaryDirectory(prefix="arka-perf-source-") as temp:
        archive = Path(temp) / "baseline.tar"
        run(["git", "archive", "-o", str(archive), BASE, "cmd", "internal", "pkg", "go.mod", "go.sum"])
        run(["tar", "-xf", str(archive), "-C", temp])
        migrate(temp, env)


def check_recorded_inputs(files):
    psql("""CREATE TABLE IF NOT EXISTS perf_fixture.input_hashes
            (name text PRIMARY KEY, sha256 text NOT NULL)""")
    for name in files:
        digest = hashlib.sha256((HERE / name).read_bytes()).hexdigest()
        saved = psql(f"""INSERT INTO perf_fixture.input_hashes VALUES ('{name}','{digest}')
                         ON CONFLICT DO NOTHING;
                         SELECT sha256 FROM perf_fixture.input_hashes WHERE name='{name}'""")
        if saved != digest:
            raise ValueError(f"snapshot was built with a different {name}; use --rebuild")


def prepare(mode, rebuild, overlay, raw):
    env = go_env()
    base_source = subprocess.run(["git", "diff", "--quiet", BASE, "--", "internal", "cmd", "pkg", "go.mod", "go.sum"]).returncode == 0
    app_paths = ["internal", "cmd", "pkg", "go.mod", "go.sum"]
    if read(["git", "ls-files", "--others", "--exclude-standard", "--", *app_paths]):
        raise ValueError("commit untracked application sources before measuring")
    if subprocess.run(["git", "diff", "--quiet", "HEAD", "--", *app_paths]).returncode:
        raise ValueError("commit application changes to identify the measured SHA")
    if mode == "baseline" and not base_source:
        raise ValueError("Baseline A requires application sources from " + BASE)
    if rebuild:
        run(container("dropdb", "-U", "arka", "--if-exists", DB))
    if psql("SELECT datname FROM pg_database WHERE datname='arka_perf_bench'", "postgres") != DB:
        run(container("createdb", "-U", "arka", "-T", "template0", DB))
    if psql("SELECT current_database()") != DB:
        raise ValueError("wrong target database")
    seeded = psql("SELECT to_regclass('perf_fixture.snapshot') IS NOT NULL") == "t"
    applied = set()
    if psql("SELECT to_regclass('public.schema_migrations') IS NOT NULL") == "t":
        applied = set(psql("SELECT version FROM schema_migrations").splitlines())
    known = {f.name for f in (ROOT / "internal/store/postgres/migrations").glob("*.sql")}
    if applied - known:
        raise ValueError("snapshot has migrations from another revision; use --rebuild")
    if not seeded:
        if base_source:
            migrate(ROOT, env)
        else:
            baseline_migrate(env)
    with (raw / "seed.log").open("w") as log:
        def apply(name):
            with (HERE / name).open() as script:
                run(container("psql", "-X", "-U", "arka", "-d", DB, "-f", "-"),
                    stdin=script, stdout=log, stderr=subprocess.STDOUT)
        apply("seed_1m.sql")
        check_recorded_inputs(["seed_1m.sql"])
        if overlay:
            apply("group_rbac.sql")
            check_recorded_inputs(["group_rbac.sql"])
        elif psql("SELECT EXISTS(SELECT FROM repositories WHERE repo_type='group')") == "t":
            raise ValueError("snapshot contains group overlay; use --overlay or --rebuild")
    started = time.monotonic()
    migrate(ROOT, env)
    migration_seconds = round(time.monotonic() - started, 3)
    if mode == "candidate":
        # A reused seed has already been vacuumed. Newly backfilled columns
        # and expression indexes still need statistics for the candidate plans.
        psql("ANALYZE")
        with (raw / "seed.log").open("a") as log:
            log.write("ANALYZE completed after candidate migrations on arka_perf_bench\n")
    return env, migration_seconds


def inventory():
    info = json.loads(psql("""SELECT json_build_object(
      'repositories',(SELECT count(*) FROM repositories),
      'assets',(SELECT count(*) FROM assets),'blobs',(SELECT count(*) FROM blobs),
      'artifacts',(SELECT count(*) FROM artifacts),'hot',(SELECT count(*) FROM assets WHERE repo_id=md5('r0')::uuid),
      'fanout',(SELECT count(*) FROM assets WHERE artifact_id=md5('a/0/fanout')::uuid),
      'audit',(SELECT count(*) FROM audit_events),'jobs',(SELECT count(*) FROM async_jobs),
      'succeeded',(SELECT count(*) FROM async_jobs WHERE status='succeeded'),
      'quota',(SELECT quota_bytes FROM repositories WHERE name='perf-r0000'),
      'db_bytes',pg_database_size(current_database()),
      'seed_seconds',(SELECT extract(epoch FROM ready_at-started_at) FROM perf_fixture.snapshot),
      'seed_started_at',(SELECT started_at FROM perf_fixture.snapshot))"""))
    expected = dict(assets=1000000, blobs=100000, artifacts=799601, hot=250000, fanout=2000,
                    audit=1000000, jobs=1000003, succeeded=1000000, quota=20000000000)
    if any(info[k] != v for k, v in expected.items()) or info["seed_seconds"] is None:
        raise ValueError(f"fixture mismatch: {info}; inspect seed.log or use --rebuild")
    info["relations"] = json.loads(psql("""SELECT json_agg(row_to_json(t)) FROM (
        SELECT relname,pg_table_size(relid) AS table_bytes,pg_indexes_size(relid) AS index_bytes
        FROM pg_stat_user_tables WHERE schemaname='public' ORDER BY pg_total_relation_size(relid) DESC) t"""))
    return info

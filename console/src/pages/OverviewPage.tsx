import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { ArrowRight, CheckCircle2, Database, HardDrive, Layers, Package } from 'lucide-react';
import { getOverview, listFormats } from '../client/sdk.gen';
import { formatBytes, unwrap } from '../lib/api';

export function OverviewPage() {
  const overview = useQuery({
    queryKey: ['overview'],
    queryFn: async () => unwrap(await getOverview()),
  });

  const formats = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const stats = overview.data;

  return (
    <div className="space-y-8">
      <div className="flex items-end justify-between">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-zinc-100">Overview</h1>
          <p className="mt-1 text-sm text-zinc-400">
            Unified micro-kernel registry with drop-in Nexus 3 URL compatibility.
          </p>
        </div>
        <Link
          to="/migrations"
          className="inline-flex items-center gap-1.5 rounded-md border border-indigo-500/30 bg-indigo-500/10 px-3 py-1.5 text-xs font-medium text-indigo-300 hover:bg-indigo-500/20"
        >
          Migrate from Nexus 3 <ArrowRight className="h-3.5 w-3.5" />
        </Link>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard icon={Database} label="Repositories" value={String(stats?.repositories ?? 0)} />
        <StatCard icon={Package} label="Artifacts" value={String(stats?.artifacts ?? 0)} />
        <StatCard icon={Layers} label="Addressable Assets" value={String(stats?.assets ?? 0)} />
        <StatCard
          icon={HardDrive}
          label="Deduplicated Storage"
          value={formatBytes(stats?.totalBytes ?? 0)}
          sub={`${stats?.uniqueBlobs ?? 0} unique blobs`}
        />
      </div>

      <section className="space-y-3">
        <div>
          <h2 className="text-sm font-medium text-zinc-200">Registered Format Plugins</h2>
          <p className="text-xs text-zinc-500">
            Dynamically discovered from <code className="text-zinc-300">/api/v1/formats</code> — zero hardcoded UI switches.
          </p>
        </div>

        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {(formats.data?.items ?? []).map((fmt) => (
            <div
              key={fmt.name}
              className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-4"
            >
              <div className="flex items-center justify-between">
                <div className="font-medium text-zinc-100">{fmt.displayName}</div>
                <span className="rounded bg-zinc-800 px-2 py-0.5 font-mono text-xs text-zinc-300">
                  {fmt.name}
                </span>
              </div>
              <p className="mt-1.5 text-xs text-zinc-400">{fmt.description}</p>
              <div className="mt-3 flex flex-wrap gap-2 text-[11px] text-zinc-300">
                {fmt.capabilities.hosted && <CapabilityBadge label="Hosted" />}
                {fmt.capabilities.proxy && <CapabilityBadge label="Proxy" />}
                {fmt.capabilities.group && <CapabilityBadge label="Group" />}
                {fmt.capabilities.nexusPathCompat && <CapabilityBadge label="Nexus /repository/* Compat" />}
              </div>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}

function StatCard({
  icon: Icon,
  label,
  value,
  sub,
}: {
  icon: typeof Database;
  label: string;
  value: string;
  sub?: string;
}) {
  return (
    <div className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-4">
      <div className="flex items-center justify-between text-zinc-400">
        <span className="text-xs font-medium">{label}</span>
        <Icon className="h-4 w-4" />
      </div>
      <div className="mt-2 text-2xl font-semibold tracking-tight text-zinc-100">{value}</div>
      {sub && <div className="mt-0.5 text-xs text-zinc-500">{sub}</div>}
    </div>
  );
}

function CapabilityBadge({ label }: { label: string }) {
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/20 bg-emerald-500/10 px-2 py-0.5 text-emerald-300">
      <CheckCircle2 className="h-3 w-3" />
      {label}
    </span>
  );
}

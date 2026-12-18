'use client';

import React from 'react';
import { useProgressStore } from '@/stores/useProgressStore';

function formatMinutes(m: number) {
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  const r = m % 60;
  return r ? `${h}h ${r}m` : `${h}h`;
}

/** Streak stats and the full badge grid, shown on the history page. */
export default function BadgesPanel() {
  const progress = useProgressStore((s) => s.progress);
  if (!progress) return null;

  const { streak, totals, badges, minCallSeconds } = progress;
  const stats = [
    { label: 'Current streak', value: `${streak.current}d` },
    { label: 'Best streak', value: `${streak.best}d` },
    { label: 'Calls', value: String(totals.calls) },
    { label: 'Time talking', value: formatMinutes(totals.minutes) },
  ];

  return (
    <section id="badges" aria-labelledby="badges-title" className="mb-10 scroll-mt-24">
      <div className="flex items-end justify-between gap-4 mb-4">
        <h2 id="badges-title" className="text-xl font-bold text-white">
          Streaks &amp; badges
        </h2>
        <p className="text-xs text-neutral-500 text-right">Calls of {Math.round(minCallSeconds / 60)}+ min count</p>
      </div>

      <dl className="grid grid-cols-2 sm:grid-cols-4 gap-2.5 mb-4">
        {stats.map((s) => (
          <div key={s.label} className="p-3.5 rounded-2xl bg-zinc-950/60 border border-white/10">
            <dt className="text-[11px] uppercase tracking-wider text-neutral-500">{s.label}</dt>
            <dd className="mt-1 text-lg font-bold text-white tabular-nums">{s.value}</dd>
          </div>
        ))}
      </dl>

      <ul className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-4 gap-2.5">
        {badges.map((b) => {
          const pct = b.target ? Math.round((b.progress / b.target) * 100) : 0;
          return (
            <li
              key={b.id}
              className={`p-3.5 rounded-2xl border ${
                b.earned ? 'bg-white/[0.06] border-white/25' : 'bg-zinc-950/60 border-white/10'
              }`}
            >
              <div className="flex items-start gap-2.5">
                <span aria-hidden="true" className={`text-2xl leading-none ${b.earned ? '' : 'grayscale opacity-40'}`}>
                  {b.emoji}
                </span>
                <div className="min-w-0">
                  <p className={`text-sm font-bold ${b.earned ? 'text-white' : 'text-neutral-300'}`}>
                    {b.name}
                    <span className="sr-only">{b.earned ? ' (earned)' : ' (locked)'}</span>
                  </p>
                  <p className="text-xs text-neutral-400 leading-snug">{b.description}</p>
                </div>
              </div>
              {b.earned ? (
                <p className="mt-2.5 text-[11px] text-neutral-500">
                  {b.earnedAt ? `Earned ${new Date(b.earnedAt).toLocaleDateString()}` : 'Earned'}
                </p>
              ) : (
                <div className="mt-2.5">
                  <div
                    className="h-1 rounded-full bg-white/10 overflow-hidden"
                    role="progressbar"
                    aria-label={`${b.name} progress`}
                    aria-valuemin={0}
                    aria-valuemax={b.target}
                    aria-valuenow={b.progress}
                  >
                    <div className="h-full bg-white/70" style={{ width: `${pct}%` }} />
                  </div>
                  <p className="mt-1 text-[11px] text-neutral-500 tabular-nums">
                    {b.progress}/{b.target}
                  </p>
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}

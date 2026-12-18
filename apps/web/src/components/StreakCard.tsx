'use client';

import React from 'react';
import Link from 'next/link';
import { ChevronRight } from 'lucide-react';
import { useProgressStore, nextBadge } from '@/stores/useProgressStore';

/** Compact streak + next-badge card for the landing page. */
export default function StreakCard() {
  const progress = useProgressStore((s) => s.progress);
  if (!progress) return null;

  const { streak, minCallSeconds } = progress;
  const minMinutes = Math.max(1, Math.round(minCallSeconds / 60));
  const next = nextBadge(progress);
  const earnedCount = progress.badges.filter((b) => b.earned).length;

  let headline: string;
  let hint: string;
  if (streak.current === 0) {
    headline = 'Start a streak';
    hint = `Finish a ${minMinutes}-minute call today.`;
  } else if (streak.activeToday) {
    headline = `${streak.current}-day streak`;
    hint = 'You talked today. See you tomorrow!';
  } else {
    headline = `${streak.current}-day streak`;
    hint = 'Talk today to keep it going.';
  }

  return (
    <section
      aria-labelledby="streak-card-title"
      className="mt-8 w-full max-w-md p-4 sm:p-5 rounded-2xl bg-zinc-950/60 border border-white/10 text-left"
    >
      <div className="flex items-center gap-3">
        <span
          aria-hidden="true"
          className={`shrink-0 w-11 h-11 rounded-xl flex items-center justify-center text-2xl ${
            streak.activeToday ? 'bg-orange-500/15' : 'bg-white/5 grayscale'
          }`}
        >
          🔥
        </span>
        <div className="min-w-0 flex-1">
          <h2 id="streak-card-title" className="text-base font-bold text-white">
            {headline}
          </h2>
          <p className={`text-sm ${streak.current > 0 && !streak.activeToday ? 'text-orange-300' : 'text-neutral-400'}`}>
            {hint}
          </p>
        </div>
        {streak.best > 0 && (
          <div className="shrink-0 text-right">
            <p className="text-[11px] uppercase tracking-wider text-neutral-500">Best</p>
            <p className="text-sm font-bold text-white tabular-nums">{streak.best}d</p>
          </div>
        )}
      </div>

      {next && (
        <div className="mt-4 pt-4 border-t border-white/10">
          <div className="flex items-center justify-between gap-3 text-sm">
            <span className="min-w-0 truncate text-neutral-300">
              <span aria-hidden="true">{next.emoji}</span> Next: <span className="font-semibold text-white">{next.name}</span>
            </span>
            <span className="shrink-0 text-xs text-neutral-400 tabular-nums">
              {next.progress}/{next.target}
            </span>
          </div>
          <div
            className="mt-2 h-1.5 rounded-full bg-white/10 overflow-hidden"
            role="progressbar"
            aria-label={`${next.name} progress`}
            aria-valuemin={0}
            aria-valuemax={next.target}
            aria-valuenow={next.progress}
          >
            <div className="h-full rounded-full bg-white" style={{ width: `${Math.round((next.progress / next.target) * 100)}%` }} />
          </div>
          <p className="mt-1.5 text-xs text-neutral-500">{next.description}</p>
        </div>
      )}

      <Link
        href="/history#badges"
        className="mt-3 -mb-1 inline-flex items-center gap-1 min-h-[44px] text-sm font-semibold text-neutral-300 hover:text-white"
      >
        All badges ({earnedCount}/{progress.badges.length})
        <ChevronRight className="w-4 h-4" />
      </Link>
    </section>
  );
}
